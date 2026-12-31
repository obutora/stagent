// Package follow is `stagent follow`: it finds the coding agent running in
// the terminal that shares its SSH connection — in the terminal's shell, or
// in the tmux / zellij / screen / herdr pane that terminal shows — or, with
// --session, in a stagent session, and streams the agent's transcript to the
// app as JSON lines on stdout until stdin closes. PROTOCOL.md ("stagent
// follow") describes the wire format.
package follow

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/obutora/stagent/internal/daemonclient"
	"github.com/obutora/stagent/internal/draft"
	"github.com/obutora/stagent/internal/harness"
	"github.com/obutora/stagent/internal/ipc"
	"github.com/obutora/stagent/internal/paths"
	"github.com/obutora/stagent/internal/ptable"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/version"
	"github.com/obutora/stagent/internal/wire"
)

const (
	// scanInterval is how often the process table is walked again.
	scanInterval = time.Second
	// tailInterval is how often the followed transcript is polled for
	// appended records.
	tailInterval = 300 * time.Millisecond
	// pageSize is the size of the first page and of each older page.
	pageSize = 60
)

// Frame names (the "t" member).
const (
	frameHello     = "hello"
	frameTarget    = "target"
	frameMessages  = "messages"
	framePage      = "page"
	frameDetail    = "detail"
	frameSubagents = "subagents"
	frameDraft     = "draft"
	frameError     = "error"
)

type helloFrame struct {
	T              string `json:"t"`
	Version        string `json:"version"`
	FollowProtocol int    `json:"follow_protocol"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
}

type targetFrame struct {
	T         string      `json:"t"`
	Mux       string      `json:"mux"`
	MuxDetail string      `json:"mux_detail,omitempty"`
	Reason    string      `json:"reason,omitempty"`
	Diag      string      `json:"diag,omitempty"`
	Agents    []agentInfo `json:"agents"`
	Selected  *string     `json:"selected"`
}

type agentInfo struct {
	Key            string `json:"key"`
	Harness        string `json:"harness"`
	PID            int    `json:"pid"`
	Cwd            string `json:"cwd"`
	Pane           string `json:"pane,omitempty"`
	TTY            string `json:"tty,omitempty"`
	Title          string `json:"title,omitempty"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	Foreground     bool   `json:"foreground"`
}

type messagesFrame struct {
	T        string         `json:"t"`
	Key      string         `json:"key"`
	Path     string         `json:"path"`
	Harness  string         `json:"harness"`
	Reset    bool           `json:"reset"`
	Messages []wire.Message `json:"messages"`
	Cursor   int64          `json:"cursor"`
}

type pageFrame struct {
	T        string         `json:"t"`
	Key      string         `json:"key"`
	Messages []wire.Message `json:"messages"`
	Cursor   int64          `json:"cursor"`
}

// detailFrame answers a detail op (transcript.Detail): the call's, its
// subagents with the newest page of each one's conversation; or, asked
// with subagent, that subagent with the page before the op's before.
type detailFrame struct {
	T         string           `json:"t"`
	CallID    string           `json:"call_id"`
	Subagent  string           `json:"subagent,omitempty"`
	Found     bool             `json:"found"`
	Input     string           `json:"input,omitempty"`
	Output    string           `json:"output,omitempty"`
	Patch     string           `json:"patch,omitempty"`
	Subagents []subagentDetail `json:"subagents,omitempty"`
	Truncated bool             `json:"truncated"`
}

// subagentDetail is a subagent and a page of its conversation.
type subagentDetail struct {
	wire.Subagent
	Messages []wire.Message `json:"messages"`
	Cursor   int64          `json:"cursor"`
}

// subagentsFrame carries the subagents of a tool row sent before, as they
// are now.
type subagentsFrame struct {
	T         string          `json:"t"`
	Key       string          `json:"key"`
	CallID    string          `json:"call_id"`
	Subagents []wire.Subagent `json:"subagents"`
}

type errorFrame struct {
	T       string `json:"t"`
	Message string `json:"message"`
}

// request is one line of stdin.
type request struct {
	Op       string  `json:"op"`
	Key      *string `json:"key"`
	Before   int64   `json:"before"`
	CallID   string  `json:"call_id"`
	Subagent string  `json:"subagent"`
}

const followUsage = `usage: stagent follow [--session ID]

Streams the coding agent running in this SSH connection's terminal — or,
with --session, in stagent session ID — to stdout as JSON lines until
stdin closes.

`

// Main runs `stagent follow` until stdin closes.
func Main(args []string) int {
	session, ok := parseArgs(args, os.Stderr)
	if !ok {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "stagent follow:", err)
		return 1
	}
	owner, err := ptable.CurrentOwner()
	if err != nil {
		fmt.Fprintln(os.Stderr, "stagent follow:", err)
		return 1
	}
	loc := newLocator(execMux{}, owner)
	var record *daemonRecord
	if session != "" {
		layout, err := paths.Resolve()
		if err != nil {
			fmt.Fprintln(os.Stderr, "stagent follow:", err)
			return 1
		}
		h := &holderSession{id: session, dial: func() (net.Conn, error) {
			return ipc.Dial(layout.HolderAddr(session), holderTimeout)
		}}
		loc.session = h.root
		record = &daemonRecord{id: session, dial: func() (net.Conn, error) {
			return daemonclient.Dial(layout, holderTimeout)
		}}
	}
	f := newFollower(os.Stdout, home, ptable.Take, loc, os.Getenv)
	f.record = record
	if layout, err := paths.Resolve(); err == nil {
		f.drafts = layout.Drafts
	}
	if err := f.run(os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, "stagent follow:", err)
		return 1
	}
	return 0
}

// parseArgs returns the session id of --session ("" without it); it
// reports usage errors on stderr.
func parseArgs(args []string, stderr io.Writer) (session string, ok bool) {
	fs := flag.NewFlagSet("stagent follow", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), followUsage)
		fs.PrintDefaults()
	}
	fs.StringVar(&session, "session", "", "follow the agent in stagent session `ID` (16 lowercase hex characters)")
	if err := fs.Parse(args); err != nil {
		return "", false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "stagent follow: unexpected argument %q\n", fs.Arg(0))
		return "", false
	}
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "session" })
	if set && !wire.ValidSessionID(session) {
		fmt.Fprintf(stderr, "stagent follow: invalid session id %q (want 16 lowercase hex characters)\n", session)
		return "", false
	}
	return session, true
}

// agent is one agent of the current target.
type agent struct {
	info    agentInfo
	id      instance
	mtime   time.Time // of its transcript
	session int64     // start of its terminal session (see candidate)
}

// selection is a picked agent.
type selection struct {
	key       string
	id        instance
	harness   string
	pane, tty string
}

// followed is the transcript being streamed.
type followed struct {
	key, path, harness string
	offset             int64 // tail position
	cursor             int64 // start of the oldest page sent
	// subs reads the transcript and links the subagents of its rows (set
	// while path is).
	subs  *transcript.Subagents
	draft drafting
}

// follower holds the state of one `stagent follow` run. Every method runs
// on the goroutine of run.
type follower struct {
	out    *wire.Codec
	home   string
	take   func() (*ptable.Snapshot, error)
	loc    *locator
	getenv func(string) string // stagent's own environment
	tr     *transcripts
	drafts string // paths.Layout.Drafts; "" follows no reply being written
	// record, set by `follow --session`, reads the daemon's record of the
	// session: its ConversationID and TranscriptPath name the conversation
	// the session's hooks reported (Pi's extension does), which the cwd
	// fallback cannot tell apart from another agent's in the same
	// directory.
	record *daemonRecord
	rec    wire.Session
	recOK  bool

	last   location // of the last scan
	agents []agent
	auto   *selection // picked automatically
	sticky *selection // picked by the app; holds until its process exits
	sent   []byte     // last target frame written
	errs   []string   // problems of the last scan, reported once
	cwds   map[instance]string
	cur    followed
}

func newFollower(w io.Writer, home string, take func() (*ptable.Snapshot, error), loc *locator, getenv func(string) string) *follower {
	return &follower{
		out:    wire.NewCodec(nil, w),
		home:   home,
		take:   take,
		loc:    loc,
		getenv: getenv,
		tr:     newTranscripts(),
		cwds:   map[instance]string{},
	}
}

// run serves until in reaches EOF. It returns an error only when stdout
// fails.
func (f *follower) run(in io.Reader) error {
	if err := f.out.Encode(helloFrame{
		T:              frameHello,
		Version:        version.Version,
		FollowProtocol: version.FollowProtocol,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
	}); err != nil {
		return err
	}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		c := wire.NewCodec(in, nil)
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			lines <- line
		}
	}()
	if err := f.scan(); err != nil {
		return err
	}
	scan := time.NewTicker(scanInterval)
	defer scan.Stop()
	tail := time.NewTicker(tailInterval)
	defer tail.Stop()
	drafts := time.NewTicker(draftInterval)
	defer drafts.Stop()
	for {
		var err error
		select {
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			err = f.handle(line)
		case <-scan.C:
			err = f.scan()
		case <-tail.C:
			err = f.tail()
		case <-drafts.C:
			err = f.lookDraft()
		}
		if err != nil {
			return err
		}
	}
}

// scan locates the agents again and publishes what changed.
func (f *follower) scan() error {
	s, err := f.take()
	if err != nil {
		return f.report([]string{"process table: " + err.Error()})
	}
	f.readRecord()
	f.last = f.loc.locate(s)
	f.agents = f.describe(s)
	if err := f.report(f.last.errs); err != nil {
		return err
	}
	if err := f.publish(); err != nil {
		return err
	}
	if f.cur.subs == nil {
		return nil
	}
	f.cur.subs.Refresh()
	return f.sendSubagents()
}

// readRecord reads the daemon's record of the followed session. The scan
// waits for the daemon's answer, bounded by holderTimeout as the holder's
// is. A daemon that does not answer leaves the record of the last scan in
// place, so a restarting daemon does not hand the agent the cwd
// fallback's conversation for a scan; one that answers without the
// session (ended, or unknown to it) drops the record.
func (f *follower) readRecord() {
	if f.record == nil {
		return
	}
	rec, found, err := f.record.read()
	if err != nil {
		return
	}
	f.rec, f.recOK = rec, found
}

// report writes the problems that were not already reported by the
// previous scan.
func (f *follower) report(errs []string) error {
	for _, e := range errs {
		if !slices.Contains(f.errs, e) {
			if err := f.sendError(e); err != nil {
				return err
			}
		}
	}
	f.errs = errs
	return nil
}

// describe turns the located candidates into agents. An agent the app
// picked stays listed while its process lives (and runs as stagent's user),
// even when the terminal no longer shows it.
func (f *follower) describe(s *ptable.Snapshot) []agent {
	cwds := map[instance]string{}
	owns := func(pid int) bool { return f.loc.owns(s, pid) }
	cl := f.tr.newClaims(s, owns, func(pid int) transcript.Roots { return f.roots(s, pid) })
	out := make([]agent, 0, len(f.last.agents))
	for _, c := range f.last.agents {
		out = append(out, f.agent(s, c, cwds, cl))
	}
	if st := f.sticky; st != nil && find(out, st.key) == nil {
		if p := s.Get(st.id.pid); p != nil && p.Start.UnixNano() == st.id.start && owns(p.PID) && harness.Of(p.Name, s.Argv(p.PID)) == st.harness {
			c := candidate{harness: st.harness, pane: st.pane, tty: st.tty}
			c.pids = sameHarness(s, p.PID, st.harness, owns, nil)
			out = append(out, f.agent(s, c, cwds, cl))
		}
	}
	f.cwds = cwds
	f.tr.endScan()
	return out
}

// roots are the transcript directories as the environment of pid
// configures them (stagent's own when unreadable).
func (f *follower) roots(s *ptable.Snapshot, pid int) transcript.Roots {
	getenv := f.getenv
	if env := s.Env(pid); env != nil {
		getenv = func(k string) string { return ptable.Lookup(env, k) }
	}
	return transcript.DefaultRoots(f.home, getenv)
}

// sameHarness returns pid and the processes of the same harness below it
// that run as stagent's user.
func sameHarness(s *ptable.Snapshot, pid int, h string, owns func(int) bool, acc []int) []int {
	acc = append(acc, pid)
	for _, c := range s.Children(pid) {
		if owns(c) && harness.Of(s.Get(c).Name, s.Argv(c)) == h {
			acc = sameHarness(s, c, h, owns, acc)
		}
	}
	return acc
}

func (f *follower) agent(s *ptable.Snapshot, c candidate, cwds map[instance]string, cl *claims) agent {
	pid := c.pids[0]
	p := s.Get(pid)
	id := instance{pid, p.Start.UnixNano()}
	roots := f.roots(s, pid)
	// Agents do not change directory; macOS pays an lsof per lookup.
	cwd, ok := f.cwds[id]
	if !ok {
		cwd = s.Cwd(pid)
	}
	path, sessionCwd := f.tr.resolve(agentFacts{
		harness:   c.harness,
		pids:      c.pids,
		start:     p.Start,
		cwd:       cwd,
		tty:       f.loc.ttyName(p.TTY),
		roots:     roots,
		argv:      s.Argv,
		openFiles: s.OpenFiles,
		claimed:   cl.claimedBy(c.pids),
	})
	// A stagent session's hooks may name the conversation the agent in it
	// writes (Pi's extension reports it), while the cwd fallback picks the
	// directory's newest conversation — another agent's when two share
	// the directory. The record, when its file exists, wins — for the
	// agent of the record's harness only: a kept shell may run agents of
	// other harnesses too, and the record names none of their
	// conversations. Any process of the user can report a hook, so the
	// path counts only as a transcript of that harness under the agent's
	// own roots: a reported ~/.ssh key or any other file outside them is
	// never streamed to the app.
	if f.recOK && f.rec.Harness == c.harness {
		if rp := f.rec.TranscriptPath; rp != "" && isTranscriptOf(roots, c.harness, rp) {
			path = rp
		} else if f.rec.ConversationID != "" && finders[c.harness].matcher != nil {
			if rp := fromSessionID(f.tr, c.harness, roots, f.rec.ConversationID); rp != "" {
				path = rp
			}
		}
	}
	cl.assign(path)
	if cwd == "" {
		cwd = sessionCwd
	}
	if cwd != "" {
		cwds[id] = cwd
	}
	a := agent{id: id, session: c.session, info: agentInfo{
		Key:            c.harness + ":" + strconv.Itoa(pid),
		Harness:        c.harness,
		PID:            pid,
		Cwd:            cwd,
		Pane:           c.pane,
		TTY:            c.tty,
		TranscriptPath: path,
		Foreground:     c.foreground,
	}}
	if path != "" {
		a.info.Title, a.mtime = f.tr.meta(c.harness, roots, path)
	}
	return a
}

func find(agents []agent, key string) *agent {
	for i := range agents {
		if agents[i].info.Key == key {
			return &agents[i]
		}
	}
	return nil
}

// isTranscriptOf reports whether p is an existing transcript file of
// harness h under roots: an absolute .jsonl path below the harness's
// transcript directory (transcript.Roots.HarnessOf, the check the daemon's
// transcript.get applies to a path it is given).
func isTranscriptOf(roots transcript.Roots, h, p string) bool {
	rh, ok := roots.HarnessOf(p)
	return ok && rh == h && isFile(p)
}

// fromSessionID finds a conversation of harness h by its id (Pi's
// conversation ids are the session ids its extension reports) among the
// harness's newest conversations. "" when it is not (yet) written.
func fromSessionID(t *transcripts, h string, roots transcript.Roots, id string) string {
	list, err := t.index(roots).List([]string{h}, newestLimit)
	if err != nil {
		return ""
	}
	for _, c := range list {
		if c.ID == id {
			return c.Path
		}
	}
	return ""
}

// choose returns the agent to follow: the app's pick while its process
// lives, else the automatic one. The automatic pick only moves when its
// agent is gone or another agent is in the foreground while it is not, so
// two agents writing in turn do not make the view flip.
func (f *follower) choose() *agent {
	if st := f.sticky; st != nil {
		if a := find(f.agents, st.key); a != nil && a.id == st.id {
			return a
		}
		f.sticky = nil
	}
	fg := false
	for _, a := range f.agents {
		fg = fg || a.info.Foreground
	}
	if au := f.auto; au != nil {
		if a := find(f.agents, au.key); a != nil && a.id == au.id && (a.info.Foreground || !fg) {
			return a
		}
	}
	var best *agent
	for i := range f.agents {
		if a := &f.agents[i]; best == nil || better(a, best) {
			best = a
		}
	}
	f.auto = nil
	if best != nil {
		f.auto = &selection{key: best.info.Key, id: best.id}
	}
	return best
}

// better ranks agents for the automatic pick: of the newest terminal
// session when several may be the tab's, then in the foreground (of the
// shown pane), then newest transcript, then newest process.
func better(a, b *agent) bool {
	if a.session != b.session {
		return a.session > b.session
	}
	if a.info.Foreground != b.info.Foreground {
		return a.info.Foreground
	}
	if !a.mtime.Equal(b.mtime) {
		return a.mtime.After(b.mtime)
	}
	return a.id.start > b.id.start
}

// publish writes the target frame if it changed and starts following the
// chosen agent's transcript. A change of the diag alone — its counts move
// with every scan — does not count.
func (f *follower) publish() error {
	sel := f.choose()
	frame := targetFrame{
		T:         frameTarget,
		Mux:       f.last.mux,
		MuxDetail: f.last.muxDetail,
		Agents:    make([]agentInfo, 0, len(f.agents)),
	}
	for _, a := range f.agents {
		frame.Agents = append(frame.Agents, a.info)
	}
	switch {
	case f.last.noTerminal:
		frame.Reason = reasonNoTerminal
	case len(f.agents) == 0:
		frame.Reason = reasonNoAgent
	case f.last.terminalAmbiguous:
		frame.Reason = reasonTerminalAmbiguous
	case f.last.ambiguous:
		frame.Reason = reasonAmbiguous
	}
	if sel != nil {
		frame.Selected = &sel.info.Key
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, f.sent) {
		f.sent = b
		if frame.Diag = f.last.diag; frame.Diag != "" {
			if b, err = json.Marshal(frame); err != nil {
				return err
			}
		}
		if err := f.out.Encode(json.RawMessage(b)); err != nil {
			return err
		}
	}
	return f.follow(sel)
}

// follow switches to a's transcript, sending its newest page, when the
// selected agent or its transcript changed.
func (f *follower) follow(a *agent) error {
	var next followed
	var since int64 // a's process start, unix ms
	if a != nil {
		next = followed{key: a.info.Key, path: a.info.TranscriptPath, harness: a.info.Harness}
		since = a.id.start / int64(time.Millisecond)
	}
	if next.key == f.cur.key && next.path == f.cur.path {
		return nil
	}
	if f.cur.draft.sent != "" {
		if err := f.out.Encode(draftFrame{T: frameDraft, Key: f.cur.key, Reset: true}); err != nil {
			return err
		}
	}
	f.cur = next
	if next.path == "" {
		return nil
	}
	subs := transcript.NewSubagents(next.path, next.harness, since)
	page, err := subs.ReadPage(0, pageSize)
	if err != nil {
		f.cur.path = "" // the next scan tries again
		return f.sendError("read transcript: " + err.Error())
	}
	f.cur.offset, f.cur.cursor, f.cur.subs = page.End, page.Cursor, subs
	if f.drafts != "" {
		f.cur.draft.path = draft.Path(f.drafts, next.harness, next.path)
		f.cur.draft.recorded(sincePrompt(page.Messages), time.Now())
	}
	if err := f.out.Encode(messagesFrame{
		T:        frameMessages,
		Key:      next.key,
		Path:     next.path,
		Harness:  next.harness,
		Reset:    true,
		Messages: nonNil(page.Messages),
		Cursor:   page.Cursor,
	}); err != nil {
		return err
	}
	return f.sendDraft()
}

// tail sends the records appended to the followed transcript and the reply
// being written after them.
func (f *follower) tail() error {
	if f.cur.path == "" {
		return nil
	}
	msgs, off, err := f.cur.subs.ReadFrom(f.cur.offset)
	if err != nil {
		return nil // gone or unreadable: the next scan resolves the transcript again
	}
	f.cur.offset = off
	if len(msgs) > 0 {
		f.cur.draft.recorded(msgs, time.Now())
		f.cur.draft.sent = "" // the app drops it with the frame
		if err := f.out.Encode(messagesFrame{
			T:        frameMessages,
			Key:      f.cur.key,
			Path:     f.cur.path,
			Harness:  f.cur.harness,
			Messages: msgs,
			Cursor:   f.cur.cursor,
		}); err != nil {
			return err
		}
	}
	if err := f.sendDraft(); err != nil {
		return err
	}
	return f.sendSubagents()
}

// sendSubagents sends the subagents of the rows sent before that changed
// since.
func (f *follower) sendSubagents() error {
	for _, u := range f.cur.subs.Updates() {
		if err := f.out.Encode(subagentsFrame{T: frameSubagents, Key: f.cur.key, CallID: u.CallID, Subagents: u.Subagents}); err != nil {
			return err
		}
	}
	return nil
}

func (f *follower) handle(line []byte) error {
	var r request
	if err := json.Unmarshal(line, &r); err != nil {
		return f.sendError("bad request: " + err.Error())
	}
	switch r.Op {
	case "select":
		return f.selectAgent(r.Key)
	case "older":
		return f.older(r.Before)
	case "detail":
		return f.detail(r)
	}
	return f.sendError(fmt.Sprintf("unknown op %q", r.Op))
}

// selectAgent pins the agent key; an empty or null key returns to the
// automatic pick.
func (f *follower) selectAgent(key *string) error {
	if key == nil || *key == "" {
		f.sticky, f.auto = nil, nil
		return f.publish()
	}
	a := find(f.agents, *key)
	if a == nil {
		return f.sendError("unknown agent " + strconv.Quote(*key))
	}
	f.sticky = &selection{key: a.info.Key, id: a.id, harness: a.info.Harness, pane: a.info.Pane, tty: a.info.TTY}
	return f.publish()
}

// older answers with the page of messages that end at byte offset before.
func (f *follower) older(before int64) error {
	if f.cur.path == "" {
		return f.sendError("no transcript is being followed")
	}
	reply := pageFrame{T: framePage, Key: f.cur.key, Messages: []wire.Message{}}
	if before > 0 {
		page, err := f.cur.subs.ReadPage(before, pageSize)
		if err != nil {
			return f.sendError("read transcript: " + err.Error())
		}
		reply.Messages, reply.Cursor = nonNil(page.Messages), page.Cursor
		f.cur.cursor = min(f.cur.cursor, page.Cursor)
	}
	return f.out.Encode(reply)
}

// detail answers with the tool call r.CallID of the followed transcript,
// its input, output and patch and its subagents' conversations, read from
// the transcript now; not found when no transcript is followed, it cannot
// be read or holds no such call. With r.Subagent, it answers with that
// subagent of the call and the page of its conversation before r.Before.
func (f *follower) detail(r request) error {
	reply := detailFrame{T: frameDetail, CallID: r.CallID, Subagent: r.Subagent}
	switch {
	case f.cur.path == "":
	case r.Subagent != "":
		if c, ok := f.cur.subs.Conversation(r.CallID, r.Subagent, r.Before); ok {
			reply.Found, reply.Subagents = true, []subagentDetail{subagentDetailOf(c)}
		}
	default:
		if d, err := transcript.ReadDetail(f.cur.path, f.cur.harness, r.CallID); err == nil {
			reply.Found, reply.Input, reply.Output, reply.Patch, reply.Truncated = d.Found, d.Input, d.Output, d.Patch, d.Truncated
		}
		if reply.Found {
			for _, c := range f.cur.subs.Conversations(r.CallID) {
				reply.Subagents = append(reply.Subagents, subagentDetailOf(c))
			}
		}
	}
	return f.out.Encode(reply)
}

func subagentDetailOf(c transcript.SubagentConversation) subagentDetail {
	return subagentDetail{Subagent: c.Subagent, Messages: nonNil(c.Messages), Cursor: c.Cursor}
}

func (f *follower) sendError(msg string) error {
	return f.out.Encode(errorFrame{T: frameError, Message: msg})
}

func nonNil(m []wire.Message) []wire.Message {
	if m == nil {
		return []wire.Message{}
	}
	return m
}
