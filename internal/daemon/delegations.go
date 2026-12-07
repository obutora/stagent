package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/proc"
	"github.com/obutora/stagent/internal/schedagent"
	"github.com/obutora/stagent/internal/task"
	"github.com/obutora/stagent/internal/wire"
)

// Delegation requests (委譲の頼み, ADR 0030). delegation.open is the one
// exception to ADR 0004: it is served only to a coding agent running in a
// stagent session, which the connection's ancestry tells (connState.lineage,
// read when the connection was accepted): walking up from the connecting
// process, an agent comes before a live session's holder_pid. A request
// starts nothing. The daemon records it in <root>/state/delegations.json,
// pushes a push without its words when no app is in the foreground, and
// only delegation.answer, refused to agents' process trees, starts the
// child: a named task of the parent's checkout from the commit its HEAD
// was on (worktree), as task.create would, or a session in the parent's
// directory (shared), as session.spawn would. The child's first turn
// ending (or its session ending before) closes the request; later turns
// change nothing. Linux and macOS only.

// delegationServed: delegation requests are taken on this OS.
var delegationServed = wire.DelegationServedOn(runtime.GOOS)

const (
	// delegationTTL is how long a request waits for its answer.
	delegationTTL = 24 * time.Hour
	// delegationKeep is how long a closed request stays (and its
	// client_request_id is recognized).
	delegationKeep = 7 * 24 * time.Hour
	// delegationGitWait bounds the git commands delegation.open runs in
	// the parent's directory.
	delegationGitWait = 10 * time.Second
	// delegationNameMax bounds the part of a worktree child's task name
	// taken from its title.
	delegationNameMax = 40
)

var (
	delegationModel     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,79}$`)
	delegationRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// delegationRec is a request as delegations.json keeps it: the request,
// the branch a worktree child's changes are looked for in when its task is
// removed (BaseBranch: the parent's branch, else the default branch), and
// whether its child was seen working (Worked: its first turn began, so its
// rest ends that turn). pid is the child's holder while it starts; waitSince
// is when this daemon began to wait for the child's session (the approval,
// or the daemon's start). NoticeMark is where its notice being typed shows
// in the parent's transcript; retryAt is when a notice that session's
// holder did not type may go to retrySession again (delegation_notice.go).
type delegationRec struct {
	wire.Delegation
	BaseBranch   string      `json:"base_branch,omitempty"`
	Worked       bool        `json:"worked,omitempty"`
	NoticeMark   *noticeMark `json:"notice_mark,omitempty"`
	pid          int
	waitSince    time.Time
	retrySession string
	retryAt      time.Time
}

// delegationsFile is the document stored in delegations.json.
type delegationsFile struct {
	Delegations []*delegationRec `json:"delegations"`
}

func loadDelegations(path string) ([]*delegationRec, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f delegationsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(f.Delegations, func(r *delegationRec) bool { return r == nil || r.ID == "" }), nil
}

// saveDelegationsLocked writes delegations.json (0600, atomically); the
// requests stay in memory when it cannot be written.
func (d *Daemon) saveDelegationsLocked() {
	f := delegationsFile{Delegations: d.delegations}
	if f.Delegations == nil {
		f.Delegations = []*delegationRec{}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(d.layout.Delegations, b)
	}
	if err != nil {
		d.logf("daemon: delegations: %v", err)
	}
}

// delegationChangedLocked saves the requests and pushes r to watchers.
func (d *Daemon) delegationChangedLocked(r *delegationRec) {
	d.saveDelegationsLocked()
	d.broadcastLocked(wire.NotifyDelegationChanged, wire.DelegationChangedParams{Delegation: r.Delegation})
}

func (d *Daemon) delegationLocked(id string) *delegationRec {
	for _, r := range d.delegations {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (d *Daemon) delegationListLocked() []wire.Delegation {
	out := make([]wire.Delegation, 0, len(d.delegations))
	for _, r := range d.delegations {
		out = append(out, r.Delegation)
	}
	return out
}

func newDelegationID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "dlg_" + hex.EncodeToString(b[:])
}

// ---------------------------------------------------------------------------
// The parent: who asks

// delegationParentLocked is the session the agent on connection cs runs
// in, with that agent's harness and argv: walking up from the connecting
// process, the first agent, then a live session's holder_pid.
func (d *Daemon) delegationParentLocked(cs *connState) (*session, harness.Ancestor, *wire.Error) {
	if cs.lineageErr != nil {
		return nil, harness.Ancestor{}, wire.Errorf(wire.ErrNotInSession, "cannot trace the connecting process: %v", cs.lineageErr)
	}
	holders := map[int]*session{}
	for _, s := range d.sessions {
		if !s.ended && s.s.HolderPID > 0 {
			holders[s.s.HolderPID] = s
		}
	}
	var agent *harness.Ancestor
	for i, a := range cs.lineage {
		if s := holders[a.PID]; s != nil {
			if agent == nil {
				return nil, harness.Ancestor{}, wire.Errorf(wire.ErrNotInSession, "only a coding agent running in a stagent session can ask (this process is not one's)")
			}
			return s, *agent, nil
		}
		if agent == nil && a.Harness != "" {
			agent = &cs.lineage[i]
		}
	}
	return nil, harness.Ancestor{}, wire.Errorf(wire.ErrNotInSession, "only a coding agent running in a stagent session can ask (no session's holder above this process)")
}

// parentOf is the parent of a request the agent agent asks from session s:
// the conversation s carries for agent's harness (conversationOf), the
// session's directory and what it is called.
func parentOf(s *session, agent harness.Ancestor) wire.DelegationParent {
	return wire.DelegationParent{
		ConversationRef: s.conversationOf(agent.Harness),
		Permission:      schedagent.PermissionOf(agent.Harness, agent.Argv), Cwd: s.s.Cwd,
		Title: s.s.Title, Nickname: s.s.Nickname, TaskID: s.s.TaskID,
	}
}

// conversationOf is the conversation the agent of harness h runs in s:
// the session's conversation when hooks name the session's agent as h's,
// else the agent is known by its session only.
func (s *session) conversationOf(h string) wire.ConversationRef {
	ref := wire.ConversationRef{SessionID: s.s.ID, Harness: h}
	if s.s.Harness == h {
		ref.ConversationID = s.s.ConversationID
	}
	return ref
}

// carries: s carries conversation c now — it runs c's harness, with c's
// conversation, or (c known by its session only) it is c's session.
func (s *session) carries(c wire.ConversationRef) bool {
	if s.s.Harness != c.Harness {
		return false
	}
	if c.ConversationID != "" {
		return s.s.ConversationID == c.ConversationID
	}
	return s.s.ID == c.SessionID
}

// ---------------------------------------------------------------------------
// delegation.open

// normalizeDelegation applies the defaults that do not depend on the
// parent and checks the request against ADR 0030's table.
func normalizeDelegation(p *wire.DelegationOpenParams) error {
	bad := func(format string, args ...any) error {
		return wire.Errorf(wire.ErrBadRequest, "delegation.open: "+format, args...)
	}
	switch {
	case strings.TrimSpace(p.Task) == "":
		return bad("task is required")
	case len(p.Task) > wire.DelegationTaskMax:
		return bad("task is longer than %d bytes", wire.DelegationTaskMax)
	case !utf8.ValidString(p.Task) || hasControl(p.Task, true):
		return bad("task has NUL or control characters")
	}
	if p.Title == "" {
		line, _, _ := strings.Cut(strings.TrimSpace(p.Task), "\n")
		p.Title = cutRunes(strings.TrimSpace(line), wire.DelegationTitleMax)
	}
	switch {
	case !utf8.ValidString(p.Title) || hasControl(p.Title, false):
		return bad("title must be one line")
	case utf8.RuneCountInString(p.Title) > wire.DelegationTitleMax:
		return bad("title is longer than %d characters", wire.DelegationTitleMax)
	case !utf8.ValidString(p.Role) || hasControl(p.Role, false):
		return bad("role must be one line")
	case utf8.RuneCountInString(p.Role) > wire.DelegationRoleMax:
		return bad("role is longer than %d characters", wire.DelegationRoleMax)
	case p.Harness != "" && !slices.Contains(wire.ScheduleHarnesses, p.Harness):
		return bad("harness must be %s", wire.ScheduleHarnessNames())
	case p.Model != "" && !delegationModel.MatchString(p.Model):
		return bad("invalid model %q", p.Model)
	case p.ClientRequestID != "" && !delegationRequestID.MatchString(p.ClientRequestID):
		return bad("client_request_id must be 1 to %d characters of A-Z a-z 0-9 . _ -", wire.DelegationClientRequestIDMax)
	}
	if p.Isolation == "" {
		p.Isolation = wire.IsolationWorktree
	}
	if p.Isolation != wire.IsolationWorktree && p.Isolation != wire.IsolationShared {
		return bad("isolation must be worktree or shared")
	}
	if p.Permission == "" {
		p.Permission = wire.PermissionRead
	}
	switch p.Permission {
	case wire.PermissionRead, wire.PermissionWrite:
	case wire.PermissionAll:
		return wire.Errorf(wire.ErrPermissionEscalation, "delegation.open: permission all cannot be asked for")
	default:
		return bad("permission must be read or write")
	}
	return nil
}

// hasControl: s has NUL or a control character other than, when
// multiline, newline and tab.
func hasControl(s string, multiline bool) bool {
	for _, r := range s {
		if multiline && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// cutRunes cuts s to at most n characters.
func cutRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// sameRequest: r asks for what p does (p normalized, with its harness).
func sameRequest(r *delegationRec, p wire.DelegationOpenParams) bool {
	return r.Task == p.Task && r.Title == p.Title && r.Role == p.Role && r.Harness == p.Harness &&
		r.Model == p.Model && r.Isolation == p.Isolation && r.Permission == p.Permission
}

// delegationOpen records the request of the agent on cs and answers at
// once (no wait for the answer).
func (d *Daemon) delegationOpen(cs *connState, p wire.DelegationOpenParams) (wire.DelegationOpenResult, error) {
	if !delegationServed {
		return wire.DelegationOpenResult{}, wire.Errorf(wire.ErrUnsupported, "delegation.open: the requesting agent's session cannot be told on this OS")
	}
	if err := normalizeDelegation(&p); err != nil {
		return wire.DelegationOpenResult{}, err
	}
	d.mu.Lock()
	parent, res, err := d.delegationCheckLocked(cs, &p)
	folder := d.eff.WorktreeFolder
	d.mu.Unlock()
	if err != nil || res != nil {
		return deref(res), err
	}
	r := &delegationRec{Delegation: wire.Delegation{
		State: wire.DelegationPending, Task: p.Task, Title: p.Title, Role: p.Role, Harness: p.Harness,
		Model: p.Model, Isolation: p.Isolation, Permission: p.Permission, ClientRequestID: p.ClientRequestID,
		Parent: parent,
	}}
	if p.Isolation == wire.IsolationWorktree {
		if err := delegationBase(r, folder); err != nil {
			return wire.DelegationOpenResult{}, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// Checked again: git ran without the lock.
	if _, res, err := d.delegationCheckLocked(cs, &p); err != nil || res != nil {
		return deref(res), err
	}
	now := d.opts.Now()
	r.ID = newDelegationID()
	r.CreatedAt, r.ExpiresAt = now.UnixMilli(), now.Add(delegationTTL).UnixMilli()
	r.Parent.Live = d.parentSessionLocked(r.Parent.ConversationRef) != nil
	d.delegations = append(d.delegations, r)
	d.delegationChangedLocked(r)
	d.pushDelegationLocked(r)
	d.armDelegationsLocked(now)
	return wire.DelegationOpenResult{DelegationID: r.ID, State: r.State}, nil
}

func deref(r *wire.DelegationOpenResult) wire.DelegationOpenResult {
	if r == nil {
		return wire.DelegationOpenResult{}
	}
	return *r
}

// delegationCheckLocked decides the request p of the agent on cs: its
// parent, p's harness, permission_escalation, the request it repeats
// (res: answer with it), conflict and too_many.
func (d *Daemon) delegationCheckLocked(cs *connState, p *wire.DelegationOpenParams) (wire.DelegationParent, *wire.DelegationOpenResult, error) {
	d.reviewDelegationsLocked(d.opts.Now())
	s, agent, werr := d.delegationParentLocked(cs)
	if werr != nil {
		return wire.DelegationParent{}, nil, werr
	}
	parent := parentOf(s, agent)
	if p.Harness == "" {
		if !slices.Contains(wire.ScheduleHarnesses, agent.Harness) {
			return parent, nil, wire.Errorf(wire.ErrBadRequest, "delegation.open: harness is required (the asking agent, %s, is not %s)", agent.Harness, wire.ScheduleHarnessNames())
		}
		p.Harness = agent.Harness
	}
	if schedagent.Exceeds(p.Permission, parent.Permission) {
		return parent, nil, wire.Errorf(wire.ErrPermissionEscalation, "delegation.open: permission %s is more than the asking agent's (%s)", p.Permission, parent.Permission)
	}
	if p.ClientRequestID != "" {
		for _, r := range d.delegations {
			if r.ClientRequestID != p.ClientRequestID || !r.Parent.Same(parent.ConversationRef) {
				continue
			}
			if !sameRequest(r, *p) {
				return parent, nil, wire.Errorf(wire.ErrConflict, "delegation.open: client_request_id %s asked for something else (%s)", p.ClientRequestID, r.ID)
			}
			return parent, &wire.DelegationOpenResult{DelegationID: r.ID, State: r.State, Existed: true}, nil
		}
	}
	pending := 0
	for _, r := range d.delegations {
		if r.State == wire.DelegationPending {
			pending++
		}
	}
	if pending >= wire.DelegationPendingMax {
		return parent, nil, wire.Errorf(wire.ErrTooMany, "delegation.open: %d requests are waiting for an answer on this host already", pending)
	}
	return parent, nil, nil
}

// delegationBase fills in where a worktree child starts: the checkout of
// the parent's directory and the commit its HEAD is on, with the branch
// that commit is on (else the default branch) as the base its changes are
// looked for in when the task is removed. Without a worktree folder, or
// outside git, the request is bad_request.
func delegationBase(r *delegationRec, folder string) error {
	bad := func(format string, args ...any) error {
		return wire.Errorf(wire.ErrBadRequest, "delegation.open: "+format, args...)
	}
	if folder == "" {
		return bad("isolation worktree needs the worktree folder (worktree_folder) set; ask with isolation shared, or set it in the app")
	}
	ctx, cancel := context.WithTimeout(context.Background(), delegationGitWait)
	defer cancel()
	env := os.Environ()
	repo, err := task.Canonical(ctx, env, r.Parent.Cwd)
	if err != nil {
		return bad("the asking agent's directory %s is not in a git checkout (%v); ask with isolation shared", r.Parent.Cwd, err)
	}
	out, err := task.Git(ctx, env, repo, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	head := strings.TrimSpace(string(out))
	if err != nil || head == "" {
		return bad("%s has no commit to start from", repo)
	}
	base, _ := task.CurrentBranch(ctx, env, repo)
	if base == "" {
		base, _ = task.DefaultBranch(ctx, env, repo)
	}
	r.Repo, r.BaseCommit, r.BaseBranch = repo, head, base
	return nil
}

// ---------------------------------------------------------------------------
// delegation.answer

// delegationAnswer applies the first answer to request p.ID: a refusal
// closes it, an approval starts its child.
func (d *Daemon) delegationAnswer(p wire.DelegationAnswerParams) (wire.DelegationAnswerResult, error) {
	if !wire.ValidLang(p.Lang) {
		return wire.DelegationAnswerResult{}, wire.Errorf(wire.ErrBadRequest, "delegation.answer: unknown lang %q", p.Lang)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.opts.Now()
	d.reviewDelegationsLocked(now)
	r := d.delegationLocked(p.ID)
	switch {
	case r == nil:
		return wire.DelegationAnswerResult{}, wire.Errorf(wire.ErrNotFound, "delegation %s", p.ID)
	case r.State != wire.DelegationPending:
		return wire.DelegationAnswerResult{Delegation: r.Delegation}, wire.Errorf(wire.ErrClosed, "delegation %s is %s", r.ID, r.State)
	}
	r.AnsweredAt, r.Lang = now.UnixMilli(), p.Lang
	if !p.Approve {
		d.delegationEndLocked(r, wire.DelegationRefused, "", nil)
		d.armDelegationsLocked(now)
		return wire.DelegationAnswerResult{Delegation: r.Delegation}, nil
	}
	r.State, r.waitSince = wire.DelegationApproved, now
	r.Child.SessionID = wire.NewSessionID()
	if r.Isolation == wire.IsolationWorktree {
		folder := d.eff.WorktreeFolder
		if folder == "" {
			d.delegationEndLocked(r, wire.DelegationFailed, "the worktree folder (worktree_folder) is not set", nil)
			d.armDelegationsLocked(now)
			return wire.DelegationAnswerResult{Delegation: r.Delegation}, nil
		}
		name := delegationTaskName(r)
		r.Child.Branch, r.Child.Worktree = name, filepath.Join(folder, filepath.Base(r.Repo), name)
	}
	// The child is called by the title, so it tells which request it came
	// from; its session takes it when it registers.
	if nick, err := checkNickname(cutRunes(r.Title, nicknameMax)); err == nil {
		d.storeNicknameLocked(r.Child.SessionID, nick, false)
	}
	d.delegationChangedLocked(r)
	d.armDelegationsLocked(now)
	go d.startDelegation(*r)
	return wire.DelegationAnswerResult{Delegation: r.Delegation}, nil
}

// delegationTaskName is the name of a worktree child's task (and branch):
// the title's ASCII words, then the request id's random part.
func delegationTaskName(r *delegationRec) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(r.Title) {
		ok := c < utf8.RuneSelf && (unicode.IsLetter(c) || unicode.IsDigit(c))
		switch {
		case ok && b.Len() < delegationNameMax:
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(c)
			dash = false
		case !ok:
			dash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" {
		slug = "delegation"
	}
	return slug + "-" + strings.TrimPrefix(r.ID, "dlg_")[:8]
}

// startDelegation starts the child of approved request r (a copy): its
// holder, as a schedule's run starts (spawnDetached); for a worktree
// child, `stagent task run` of a named task registered now, as
// task.create does.
func (d *Daemon) startDelegation(r delegationRec) {
	env := d.detachedEnv("delegation " + r.ID)
	fail := func(err error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if cur := d.delegationLocked(r.ID); cur != nil && cur.State == wire.DelegationApproved {
			d.delegationEndLocked(cur, wire.DelegationFailed, "start: "+err.Error(), nil)
			d.armDelegationsLocked(d.opts.Now())
		}
	}
	exe, err := daemonclient.Exe()
	if err != nil {
		fail(err)
		return
	}
	sid := r.Child.SessionID
	command := schedagent.InteractiveArgv(r.Harness, r.Model, r.Permission, r.Task)
	cwd, taskID := r.Parent.Cwd, ""
	if r.Isolation == wire.IsolationWorktree {
		cwd = r.Child.Worktree
		if ents, err := os.ReadDir(cwd); err == nil && len(ents) > 0 || err != nil && !os.IsNotExist(err) {
			fail(errors.New(cwd + " exists and is not an empty directory"))
			return
		}
		res, err := d.taskRegister(wire.TaskRegisterParams{
			Repo: r.Repo, Kind: wire.TaskKindName, Name: r.Child.Branch, Branch: r.Child.Branch,
			Base: r.BaseBranch, BaseCommit: r.BaseCommit, Worktree: cwd, SessionID: sid,
			DelegatedBy: delegatedBy(&r),
		})
		if err == nil && res.Existed {
			err = errors.New("task " + res.Task.ID + " exists already")
		}
		if err != nil {
			fail(err)
			return
		}
		taskID = res.Task.ID
		d.mu.Lock()
		if cur := d.delegationLocked(r.ID); cur != nil {
			cur.Child.TaskID = taskID
			d.delegationChangedLocked(cur)
		}
		d.mu.Unlock()
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			d.taskProgress(nil, wire.TaskProgressParams{ID: taskID, Stage: wire.TaskStageWorktree, Error: err.Error()})
			fail(err)
			return
		}
		command = append([]string{exe, "task", "run", taskID, "--"}, command...)
	} else if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		fail(errors.New(cwd + " is not a directory"))
		return
	}
	var extra []string
	if taskID != "" {
		extra = []string{"--task=" + taskID}
	}
	pid, outsideGUI, err := d.spawnDetached(exe, sid, cwd, extra, command, env)
	if errors.Is(err, errClosing) {
		return
	}
	if err != nil {
		if taskID != "" {
			d.taskProgress(nil, wire.TaskProgressParams{ID: taskID, Stage: wire.TaskStageFetch, Error: err.Error()})
			os.Remove(cwd) // only when still empty
		}
		fail(err)
		return
	}
	if outsideGUI {
		d.logf("daemon: delegation %s: child started outside the GUI login session", r.ID)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if cur := d.delegationLocked(r.ID); cur != nil && cur.State == wire.DelegationApproved {
		cur.pid = pid
	}
}

// ---------------------------------------------------------------------------
// The child

// delegationEndLocked closes r in state (a final one) with msg (one line)
// and the child's exit code. Its notice to the parent waits from now on:
// it is looked at once the change that closed r is done, so that the
// requests closing with it go in the same message.
func (d *Daemon) delegationEndLocked(r *delegationRec, state, msg string, exitCode *int) {
	now := d.opts.Now()
	r.State, r.EndedAt = state, now.UnixMilli()
	r.Error = clipLine(msg, taskErrorMax)
	r.ExitCode = exitCode
	r.pid = 0
	if id := r.Child.SessionID; id != "" && d.sessions[id] == nil {
		d.storeNicknameLocked(id, "", false) // its session never came
	}
	r.Notice = &wire.DelegationNotice{State: wire.DelegationNoticePending, At: r.EndedAt}
	d.delegationChangedLocked(r)
	d.armNoticesLocked(now, now)
}

func (d *Daemon) delegationOfChildLocked(sessionID string) *delegationRec {
	for _, r := range d.delegations {
		if r.Child.SessionID == sessionID && (r.State == wire.DelegationApproved || r.State == wire.DelegationRunning) {
			return r
		}
	}
	return nil
}

// delegationSessionLocked follows session s for the requests: a child
// that registered runs; one that worked (its first turn began; a worktree
// child's once its task is ready) and rests now — idle, or waiting for
// input with no question — completed. The parents' liveness follows too,
// and the notices (noticeSessionLocked).
func (d *Daemon) delegationSessionLocked(s *session) {
	if !delegationServed || d.closed {
		return
	}
	d.noticeSessionLocked(s)
	for _, r := range d.delegations {
		if wire.DelegationClosed(r.State) || r.Parent.SessionID != s.s.ID && !s.carries(r.Parent.ConversationRef) {
			continue
		}
		if live := d.parentSessionLocked(r.Parent.ConversationRef) != nil; live != r.Parent.Live {
			r.Parent.Live = live
			d.delegationChangedLocked(r)
		}
	}
	r := d.delegationOfChildLocked(s.s.ID)
	if r == nil || s.ended {
		return
	}
	changed := false
	if r.State == wire.DelegationApproved {
		r.State, r.pid, changed = wire.DelegationRunning, 0, true
	}
	if !r.Worked && s.s.State == wire.StateWorking && d.childReadyLocked(r) {
		r.Worked, changed = true, true
	}
	if r.Worked && (s.s.State == wire.StateIdle || s.s.State == wire.StateWaitingInput && s.s.Question == nil) {
		if r.Reply == "" {
			r.Reply = s.s.LastMessage
		}
		d.delegationEndLocked(r, wire.DelegationCompleted, "", nil)
		d.armDelegationsLocked(d.opts.Now())
		return
	}
	if changed {
		d.delegationChangedLocked(r)
	}
}

// childReadyLocked: r's child is its agent now (a worktree child's task is
// ready; a shared child is from the start).
func (d *Daemon) childReadyLocked(r *delegationRec) bool {
	if r.Child.TaskID == "" {
		return r.Isolation == wire.IsolationShared
	}
	t := d.taskLocked(r.Child.TaskID)
	return t != nil && t.State == wire.TaskReady
}

// delegationReplyLocked keeps reply, the end of a turn of session s, as
// the last reply of the child it is while its first turn runs.
func (d *Daemon) delegationReplyLocked(s *session, reply string) {
	if !delegationServed || reply == "" {
		return
	}
	if r := d.delegationOfChildLocked(s.s.ID); r != nil {
		r.Reply = cutUTF8(reply, wire.DelegationReplyMax)
	}
}

// cutUTF8 cuts s to at most n bytes on a character boundary.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// delegationChildEndedLocked: session s ended. A child whose first turn
// had not ended is done: by itself with exit code 0 completed, else
// failed; ended by a person (session.end, a hangup), lost or cut by the
// host's restart, interrupted.
func (d *Daemon) delegationChildEndedLocked(s *session, exitCode int, lost, hungUp bool) {
	if !delegationServed {
		return
	}
	r := d.delegationOfChildLocked(s.s.ID)
	if r == nil {
		// A closed request kept for this child may be forgotten now.
		if d.delegatedByLocked(s.s.ID) != nil {
			d.armDelegationsLocked(d.opts.Now())
		}
		return
	}
	code := exitCode
	switch {
	case lost:
		d.delegationEndLocked(r, wire.DelegationInterrupted, "session lost", nil)
	case hungUp || s.endSignal != "":
		d.delegationEndLocked(r, wire.DelegationInterrupted, "ended from the app", &code)
	case exitCode == 0:
		if r.Reply == "" {
			r.Reply = s.s.LastMessage
		}
		d.delegationEndLocked(r, wire.DelegationCompleted, "", &code)
	default:
		msg := "exited with code " + strconv.Itoa(exitCode)
		if t := d.taskLocked(r.Child.TaskID); t != nil && t.State == wire.TaskFailed && t.Error != "" {
			msg = t.Error
		}
		d.delegationEndLocked(r, wire.DelegationFailed, msg, &code)
	}
	d.armDelegationsLocked(d.opts.Now())
}

// ---------------------------------------------------------------------------
// Lifetimes

// reviewDelegationsLocked expires the pending requests past their time,
// fails an approved one whose child did not register (its holder exited,
// or the start grace went by), interrupts a running one whose child's
// session did not come back after the daemon's restart within that grace,
// forgets the closed ones whose time came (forgetAtLocked) — a notice that
// never went is disposed first, and watchers told — and sets the timer of
// the next review.
func (d *Daemon) reviewDelegationsLocked(now time.Time) {
	ms := now.UnixMilli()
	forget := map[*delegationRec]bool{}
	for _, r := range d.delegations {
		waiting := (r.State == wire.DelegationApproved || r.State == wire.DelegationRunning) && d.sessions[r.Child.SessionID] == nil
		late := now.Sub(r.waitSince) >= d.startGrace()
		switch {
		case r.State == wire.DelegationPending && ms >= r.ExpiresAt:
			d.delegationEndLocked(r, wire.DelegationExpired, "", nil)
		case waiting && r.State == wire.DelegationApproved && r.pid > 0 && !proc.Alive(r.pid):
			d.delegationEndLocked(r, wire.DelegationFailed, holderExitedDuringStart(d.holderLog(r.Child.SessionID)), nil)
		case waiting && r.State == wire.DelegationApproved && late:
			d.delegationEndLocked(r, wire.DelegationFailed, "the child's session did not start", nil)
		case waiting && late:
			d.delegationEndLocked(r, wire.DelegationInterrupted, "session lost", nil)
		case wire.DelegationClosed(r.State):
			if at, ok := d.forgetAtLocked(r); ok && !now.Before(at) {
				forget[r] = true
				if r.Notice != nil && r.Notice.State == wire.DelegationNoticePending {
					r.Notice = &wire.DelegationNotice{State: wire.DelegationNoticeDisposed, At: ms}
					d.delegationChangedLocked(r)
				}
			}
		}
	}
	if len(forget) > 0 {
		d.delegations = slices.DeleteFunc(d.delegations, func(r *delegationRec) bool { return forget[r] })
		d.saveDelegationsLocked()
	}
	d.armDelegationsLocked(now)
}

// forgetAtLocked is when closed request r is forgotten, and its
// client_request_id with it: delegationKeep after it closed, but not
// while its child's session lives (ok false: that session's end looks
// again), whose delegated_by comes from r, nor within the start grace after
// the daemon's restart, while that session may register again.
func (d *Daemon) forgetAtLocked(r *delegationRec) (at time.Time, ok bool) {
	at = time.UnixMilli(r.EndedAt).Add(delegationKeep)
	if r.Child.SessionID == "" {
		return at, true
	}
	switch s := d.sessions[r.Child.SessionID]; {
	case s == nil:
		if back := r.waitSince.Add(d.startGrace()); back.After(at) {
			at = back
		}
	case !s.ended:
		return time.Time{}, false
	}
	return at, true
}

// startGrace is how long a child's session has to register: a schedule
// run's grace and as long again for a worktree child's task, which
// registers before the holder starts (60 s by default).
func (d *Daemon) startGrace() time.Duration { return 2 * d.opts.RunStartGrace }

// armDelegationsLocked sets the timer of the next review: the first
// pending request's expiry, approved child's start limit or closed
// request's removal.
func (d *Daemon) armDelegationsLocked(now time.Time) {
	var next time.Time
	at := func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	for _, r := range d.delegations {
		switch {
		case r.State == wire.DelegationPending:
			at(time.UnixMilli(r.ExpiresAt))
		case r.State == wire.DelegationApproved || r.State == wire.DelegationRunning && d.sessions[r.Child.SessionID] == nil:
			at(r.waitSince.Add(d.startGrace()))
		case wire.DelegationClosed(r.State):
			if t, ok := d.forgetAtLocked(r); ok {
				at(t)
			}
		}
	}
	if d.delegTimer != nil {
		d.delegTimer.Stop()
		d.delegTimer = nil
	}
	if next.IsZero() || d.closed {
		return
	}
	wait := max(next.Sub(now), time.Second)
	d.delegTimer = d.opts.AfterFunc(wait, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closed {
			return
		}
		d.reviewDelegationsLocked(d.opts.Now())
	})
}

// restoreDelegationsLocked takes the requests back after a restart: the
// session of a child that was starting or running has the start grace from
// now on to register (again), and the notices the daemon stopped amid
// typing are settled.
func (d *Daemon) restoreDelegationsLocked() {
	now := d.opts.Now()
	for _, r := range d.delegations {
		r.waitSince = now
	}
	d.settleNoticesLocked()
	d.reviewDelegationsLocked(now)
}

// ---------------------------------------------------------------------------
// Push

// pushDelegationLocked pushes that r came, without any of its words (ntfy
// has no end-to-end encryption), when no app is in the foreground.
func (d *Daemon) pushDelegationLocked(r *delegationRec) {
	cfg := d.eff.Notify
	n := wire.NotificationData{
		Title: notify.Text(cfg.Lang, notify.PhraseDelegationRequest), Body: notify.Text(cfg.Lang, notify.PhraseDelegationAnswer),
		Level: wire.LevelInfo, Reason: wire.ReasonDelegation, DelegationID: r.ID,
	}
	if !notify.Enabled(cfg) || !notify.Wants(cfg, n) || d.appForegroundLocked() {
		return
	}
	d.digest.Add(n, time.Duration(cfg.DigestWindowMs)*time.Millisecond)
}

// ---------------------------------------------------------------------------
// Reading

// delegationGet is request id.
func (d *Daemon) delegationGet(id string) (wire.Delegation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reviewDelegationsLocked(d.opts.Now())
	r := d.delegationLocked(id)
	if r == nil {
		return wire.Delegation{}, wire.Errorf(wire.ErrNotFound, "delegation %s", id)
	}
	return r.Delegation, nil
}

// delegationList lists the requests, those of the caller's own parent
// conversation only with Mine.
func (d *Daemon) delegationList(cs *connState, p wire.DelegationListParams) wire.DelegationListResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reviewDelegationsLocked(d.opts.Now())
	if !p.Mine {
		return wire.DelegationListResult{Delegations: d.delegationListLocked()}
	}
	out := []wire.Delegation{}
	s, agent, werr := d.delegationParentLocked(cs)
	if werr != nil {
		return wire.DelegationListResult{Delegations: out}
	}
	parent := parentOf(s, agent)
	for _, r := range d.delegations {
		if r.Parent.Same(parent.ConversationRef) {
			out = append(out, r.Delegation)
		}
	}
	return wire.DelegationListResult{Delegations: out}
}
