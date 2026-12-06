package transcript

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// SubagentEvent is what one record tells of a subagent (an Entry of
// RoleSubagent): its id, tied to the tool call that started it when the
// entry's CallID is set, and what became of it.
type SubagentEvent struct {
	// ID is the harness's id of the subagent (Claude Code's agentId,
	// Codex's thread id, omp's task id); "" when the record names only the
	// call, whose subagents Status is then about.
	ID   string
	Name string
	// Status is wire.SubagentRunning, SubagentCompleted or SubagentFailed;
	// "" when the record only links the subagent to its call.
	Status string
}

// subagentEvent is the entry of a record's report on a subagent.
func subagentEvent(callID, id, name, status string, t int64) Entry {
	return Entry{Role: RoleSubagent, CallID: callID, Time: t, Sub: &SubagentEvent{ID: id, Name: name, Status: status}}
}

// spawnTools are the tools of each harness that start subagents whose
// conversations the harness keeps in files of their own.
var spawnTools = map[string]map[string]bool{
	wire.HarnessClaude: {"Task": true, "Agent": true},
	wire.HarnessCodex:  {"spawn_agent": true},
	wire.HarnessOmp:    {"task": true},
}

// subagentHarness is the format a harness's subagent conversations are
// read with.
var subagentHarness = map[string]string{
	wire.HarnessClaude: claudeSidechain,
	wire.HarnessCodex:  wire.HarnessCodex,
	wire.HarnessOmp:    wire.HarnessOmp,
}

// subagentPage is the number of a subagent's newest messages a
// conversation (Subagents.Conversation) carries per page.
const subagentPage = 30

// Subagents follows the subagents the tool calls of one transcript start:
// it reads the transcript's pages and appended records as ReadPage and
// ReadFrom do, links each subagent-starting tool call (spawnTools) to the
// subagents it started, and sets them on the call's row. What a subagent
// does is read from its own conversation file. Not safe for concurrent
// use.
type Subagents struct {
	path, harness string
	// since is when the agent's process writing the transcript started
	// (unix ms; 0 unknown): a subagent that started before it and has no
	// end reported died with an earlier process.
	since  int64
	calls  map[string]*spawnCall // by call id; calls that are no spawns too
	agents map[string]*subagent  // by subagent id
	// sent are the subagents last handed out on each spawn row handed out
	// (Updates reports the rows whose subagents changed since).
	sent map[string][]wire.Subagent
	// claudeMeta: the meta files of Claude Code's subagents directory
	// read so far, and the directory's mtime when last listed.
	claudeMeta    map[string]bool
	claudeDirTime int64
}

// spawnCall is one tool call as far as subagents go.
type spawnCall struct {
	spawn bool     // a subagent-starting call
	time  int64    // of the call
	ids   []string // the subagents it started, in the order linked
	state          // a report of the call, about all of its subagents
}

// state is a reported status and the record (offset) and time it was
// reported at; the record furthest in the file wins.
type state struct {
	status string
	at     int64 // offset of the record; -1 none
	time   int64
}

func (s *state) set(status string, at, t int64) {
	if status != "" && (s.status == "" || at >= s.at) {
		s.status, s.at, s.time = status, at, t
	}
}

// subagent is one subagent of the transcript.
type subagent struct {
	id, name, call string
	state
	seen int64 // earliest time a record reported it
	// path is its conversation file ("" not found yet); size the file's
	// size when last read (-1 never), started the time of its first
	// record, last the newest row as one line.
	path    string
	size    int64
	started int64
	last    string
	// final: the file was read after the subagent ended.
	final bool
	// own is what its conversation tells of its last turn (Codex's:
	// codexTurnState), which wins over the reports when newer.
	own state
}

// NewSubagents follows the subagents of harness's transcript at path,
// written by the agent's process that started at since (unix ms; 0
// unknown).
func NewSubagents(path, harness string, since int64) *Subagents {
	return &Subagents{
		path: path, harness: harness, since: since,
		calls:  map[string]*spawnCall{},
		agents: map[string]*subagent{},
		sent:   map[string][]wire.Subagent{},
	}
}

// ReadPage is transcript.ReadPage, the subagent-starting rows carrying
// their subagents.
func (s *Subagents) ReadPage(before int64, limit int) (Page, error) {
	p, err := readPage(s.path, s.harness, before, limit, s.observe)
	if err == nil {
		s.annotate(p.Messages)
	}
	return p, err
}

// ReadFrom is transcript.ReadFrom, the subagent-starting rows carrying
// their subagents.
func (s *Subagents) ReadFrom(offset int64) ([]wire.Message, int64, error) {
	ms, next, err := readFrom(s.path, s.harness, offset, s.observe)
	s.annotate(ms)
	return ms, next, err
}

// SubagentUpdate is the subagents of a spawn row handed out before, as
// they are now.
type SubagentUpdate struct {
	CallID    string
	Subagents []wire.Subagent
}

// Updates are the spawn rows handed out (ReadPage, ReadFrom) whose
// subagents changed since, in call id order.
func (s *Subagents) Updates() []SubagentUpdate {
	var out []SubagentUpdate
	for id, sent := range s.sent {
		if now := s.list(id); !slices.Equal(now, sent) {
			s.sent[id] = now
			out = append(out, SubagentUpdate{CallID: id, Subagents: now})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CallID < out[j].CallID })
	return out
}

// Refresh reads again what the subagents of the rows handed out do: it
// looks for the conversations not found yet and reads those that grew
// while their subagent runs (once more after it ended). Updates reports
// what changed.
func (s *Subagents) Refresh() {
	if s.harness == wire.HarnessClaude && len(s.sent) > 0 {
		s.readClaudeMeta()
	}
	for id := range s.sent {
		for _, a := range s.calls[id].ids {
			s.resolveAgent(s.agents[a])
		}
	}
}

// SubagentConversation is a subagent and a page of its conversation,
// whose rows carry neither call ids nor questions: they cannot be opened.
type SubagentConversation struct {
	wire.Subagent
	Page
}

// Conversations are the subagents of the call callID, each with the page
// of its newest messages; none when the call starts no subagents or none
// is known (yet).
func (s *Subagents) Conversations(callID string) []SubagentConversation {
	c := s.calls[callID]
	if c == nil || !c.spawn {
		return nil
	}
	s.resolve(callID)
	var out []SubagentConversation
	for _, id := range c.ids {
		out = append(out, s.conversation(s.agents[id], 0))
	}
	return out
}

// Conversation is the subagent id of the call callID with the page of its
// messages before byte offset before (0: the newest); false when the call
// started no such subagent.
func (s *Subagents) Conversation(callID, id string, before int64) (SubagentConversation, bool) {
	a := s.agents[id]
	if a == nil || a.call != callID || !s.calls[callID].spawn {
		return SubagentConversation{}, false
	}
	s.resolveAgent(a)
	return s.conversation(a, before), true
}

func (s *Subagents) conversation(a *subagent, before int64) SubagentConversation {
	out := SubagentConversation{Subagent: s.subagentOf(a)}
	if a.path == "" {
		return out
	}
	p, err := ReadPage(a.path, subagentHarness[s.harness], before, subagentPage)
	if err != nil {
		return out
	}
	for i := range p.Messages {
		m := &p.Messages[i]
		m.CallID, m.Ask, m.Subagents = "", nil, nil
	}
	out.Page = p
	return out
}

// observe takes in the entries of the record at offset at.
func (s *Subagents) observe(es []Entry, at int64) {
	if _, ok := spawnTools[s.harness]; !ok {
		return
	}
	for _, e := range es {
		switch {
		case e.Role == RoleTool && e.CallID != "" && spawnTools[s.harness][e.ToolName]:
			c := s.call(e.CallID)
			c.spawn, c.time = true, e.Time
		case e.Role == RoleSubagent && e.Sub.ID != "":
			a := s.link(e.CallID, e.Sub.ID, e.Sub.Name)
			a.set(e.Sub.Status, at, e.Time)
			if e.Time > 0 && (a.seen == 0 || e.Time < a.seen) {
				a.seen = e.Time
			}
		case e.Role == RoleSubagent && e.CallID != "":
			s.call(e.CallID).set(e.Sub.Status, at, e.Time)
		}
	}
}

func (s *Subagents) call(id string) *spawnCall {
	c := s.calls[id]
	if c == nil {
		c = &spawnCall{state: state{at: -1}}
		s.calls[id] = c
	}
	return c
}

// link records the subagent id, started by the call callID when it is
// not "".
func (s *Subagents) link(callID, id, name string) *subagent {
	a := s.agents[id]
	if a == nil {
		a = &subagent{id: id, state: state{at: -1}, size: -1}
		s.agents[id] = a
	}
	if a.name == "" {
		a.name = name
	}
	if callID != "" && a.call == "" {
		a.call = callID
		c := s.call(callID)
		c.ids = append(c.ids, id)
	}
	return a
}

// annotate sets the subagents of the spawn rows of ms, which are handed
// out.
func (s *Subagents) annotate(ms []wire.Message) {
	for i := range ms {
		m := &ms[i]
		if m.Role != RoleTool || m.CallID == "" || !spawnTools[s.harness][m.ToolName] {
			continue
		}
		s.resolve(m.CallID)
		m.Subagents = s.list(m.CallID)
		s.sent[m.CallID] = m.Subagents
	}
}

// list is the subagents of the call callID as known now.
func (s *Subagents) list(callID string) []wire.Subagent {
	c := s.calls[callID]
	if c == nil {
		return nil
	}
	var out []wire.Subagent
	for _, id := range c.ids {
		out = append(out, s.subagentOf(s.agents[id]))
	}
	return out
}

func (s *Subagents) subagentOf(a *subagent) wire.Subagent {
	st := a.state
	if c := s.calls[a.call]; c != nil && c.status != "" && (st.status == "" || c.at > st.at) {
		st = c.state
	}
	if a.own.status != "" && a.own.time > st.time {
		st = a.own
	}
	sub := wire.Subagent{ID: a.id, Name: a.name, Status: st.status, Last: a.last}
	sub.Started = a.started
	if sub.Started == 0 {
		sub.Started = a.seen
	}
	if sub.Started == 0 && s.calls[a.call] != nil {
		sub.Started = s.calls[a.call].time
	}
	switch {
	case sub.Status != "" && sub.Status != wire.SubagentRunning:
		sub.Ended = st.time
	case s.since > 0 && sub.Started > 0 && sub.Started < s.since:
		// It ran in an earlier process of the agent, which ended without
		// its end being written.
		sub.Status, sub.Ended = wire.SubagentFailed, s.since
	default:
		sub.Status = wire.SubagentRunning
	}
	return sub
}

// resolve links the subagents of the call callID that only their files
// tell of, finds their conversations and reads them where they changed.
func (s *Subagents) resolve(callID string) {
	c := s.calls[callID]
	if c == nil || !c.spawn {
		return
	}
	if s.harness == wire.HarnessClaude {
		s.readClaudeMeta()
	}
	for _, id := range c.ids {
		s.resolveAgent(s.agents[id])
	}
}

// resolveAgent finds a's conversation and reads it if it grew while a
// runs, or for the first time since a ended.
func (s *Subagents) resolveAgent(a *subagent) {
	running := s.subagentOf(a).Status == wire.SubagentRunning
	if a.final && !running {
		return
	}
	if a.path == "" {
		a.path = s.findConversation(a.id)
		if a.path == "" {
			a.final = !running
			return
		}
	}
	st, err := os.Stat(a.path)
	if err != nil {
		a.final = !running
		return
	}
	if st.Size() != a.size {
		a.size = st.Size()
		if a.started == 0 {
			a.started = firstRecordTime(a.path)
		}
		if p, err := ReadPage(a.path, subagentHarness[s.harness], 0, 1); err == nil && len(p.Messages) > 0 {
			a.last = lastLine(p.Messages[len(p.Messages)-1])
		}
		if s.harness == wire.HarnessCodex {
			a.own.status, a.own.time = CodexTurnState(a.path)
		}
	}
	a.final = s.subagentOf(a).Status != wire.SubagentRunning
}

// codexTurnLookback bounds how far from the end of a Codex rollout its
// last turn event is looked for.
const codexTurnLookback = 1 << 20

// CodexTurnState is what the last turn event of the Codex rollout at path
// tells, and when: task_started running, task_complete completed,
// turn_aborted failed — a subagent whose parent's turn ended before it
// reports nothing to the parent, so only its own rollout tells that it
// ended. "" when none is found.
func CodexTurnState(path string) (string, int64) {
	if path == "" {
		return "", 0
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0
	}
	end := completeEnd(f, st.Size())
	sc := newReverseScanner(f, end)
	for {
		line, start, ok, err := sc.prev()
		if !ok || err != nil || end-start > codexTurnLookback {
			return "", 0
		}
		if !bytes.Contains(line, []byte(`"event_msg"`)) {
			continue
		}
		var r struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type string `json:"type"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		switch r.Payload.Type {
		case "task_started":
			return wire.SubagentRunning, parseTime(r.Timestamp)
		case "task_complete":
			return wire.SubagentCompleted, parseTime(r.Timestamp)
		case "turn_aborted":
			return wire.SubagentFailed, parseTime(r.Timestamp)
		}
	}
}

// findConversation is the file of the conversation of subagent id, ""
// when there is none (yet).
func (s *Subagents) findConversation(id string) string {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\*?[`) {
		return ""
	}
	var p string
	switch s.harness {
	case wire.HarnessClaude:
		// <project>/<session>/subagents/agent-<id>.jsonl
		p = filepath.Join(claudeSubagentDir(s.path), "agent-"+id+".jsonl")
	case wire.HarnessOmp:
		// <sessions>/<project>/<timestamp>_<id>/<task id>.jsonl
		p = filepath.Join(strings.TrimSuffix(s.path, ".jsonl"), id+".jsonl")
	case wire.HarnessCodex:
		return CodexThread(s.path, id)
	default:
		return ""
	}
	if !isFile(p) {
		return ""
	}
	return p
}

// CodexThread is the rollout of Codex thread id (a subagent's), whose
// parent's rollout is parent:
// <codex home>/sessions/YYYY/MM/DD/rollout-<ts>-<thread id>.jsonl, under
// the day the thread started — the parent's or a later one. "" when there
// is none (yet).
func CodexThread(parent, id string) string {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\*?[`) {
		return ""
	}
	sessions := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(parent))))
	for _, dir := range []string{filepath.Dir(parent), filepath.Join(sessions, "*", "*", "*")} {
		if m, _ := filepath.Glob(filepath.Join(dir, "rollout-*-"+id+".jsonl")); len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

// claudeSubagentDir is the directory of the subagent conversations of the
// Claude Code transcript at path.
func claudeSubagentDir(path string) string {
	return filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
}

// readClaudeMeta links the subagents Claude Code's meta files
// (agent-<id>.meta.json beside each conversation) tie to the tool call
// that started them (toolUseId): a call that waits for its subagent
// records nothing of it until it ends. The directory is listed again only
// when it changed.
func (s *Subagents) readClaudeMeta() {
	dir := claudeSubagentDir(s.path)
	st, err := os.Stat(dir)
	if err != nil || st.ModTime().UnixNano() == s.claudeDirTime {
		return
	}
	s.claudeDirTime = st.ModTime().UnixNano()
	names, err := filepath.Glob(filepath.Join(dir, "agent-*.meta.json"))
	if err != nil {
		return
	}
	if s.claudeMeta == nil {
		s.claudeMeta = map[string]bool{}
	}
	for _, name := range names {
		if s.claudeMeta[name] {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		s.claudeMeta[name] = true
		var meta struct {
			ToolUseID   string `json:"toolUseId"`
			Description string `json:"description"`
		}
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(name), "agent-"), ".meta.json")
		if json.Unmarshal(b, &meta) == nil && meta.ToolUseID != "" && id != "" {
			s.link(meta.ToolUseID, id, meta.Description)
		}
	}
}

// firstRecordTime is the time of the first of the first records of a
// conversation file that carries one (unix ms, 0 none).
func firstRecordTime(path string) int64 {
	var t int64
	forLines(path, 0, 3, func(line []byte, _ bool) bool {
		if s, ok := stringAfter(line, []byte(`"timestamp":"`)); ok {
			t = parseTime(s)
		}
		return t == 0
	}, nil)
	return t
}

// lastLine is a row as one line: a tool row's tool and summary, the last
// line of any other row's text.
func lastLine(m wire.Message) string {
	if m.Role == RoleTool {
		return oneLine(strings.TrimSpace(m.ToolName+" "+m.Text), maxSummary)
	}
	text := strings.TrimSpace(m.Text)
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = text[i+1:]
	}
	return oneLine(text, maxSummary)
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
