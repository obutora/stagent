package detect

import (
	"bytes"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/osckv"
	"github.com/obutora/stagent/internal/wire"
)

// Program status protocol (OSC 7501): a program reports what it is doing
// as records, one per id. The limits are the protocol's.
const (
	maxProgramSeq      = 4096 // whole sequence, OSC through ST
	maxProgramKey      = 16
	maxProgramMsgB64   = 2732
	MaxProgramMsg      = 2048
	maxProgramTitleB64 = 256
	MaxProgramTitle    = 192
	MaxProgramApp      = 32
	maxProgramID       = 128
	maxProgramSegment  = 32
	maxProgramDepth    = 8
	maxProgramRecords  = 256
)

// programReply answers the feature query (OSC 7501 ; ?).
const programReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

// ProgramStateClear removes records rather than setting a state.
const ProgramStateClear = "clear"

// ValidProgramState reports whether s is a report's state: one of the
// wire.Program* states or ProgramStateClear.
func ValidProgramState(s string) bool {
	switch s {
	case wire.ProgramIdle, wire.ProgramWorking, wire.ProgramDone, wire.ProgramBlocked, wire.ProgramError, ProgramStateClear:
		return true
	}
	return false
}

// programReport is one valid OSC 7501 report. progress is -1 when absent.
type programReport struct {
	id, state, kind, app, title, msg string
	progress                         int
}

// parseProgramReport parses the body of an OSC 7501 report (after
// "7501;"). ok is false when the report is to be ignored whole: over a
// limit, undecodable or control characters in its text, no or an unknown
// state, or a malformed id. Malformed pairs are skipped; unknown keys and
// values that do not go with the state are dropped.
func parseProgramReport(body []byte) (r programReport, ok bool) {
	vals := map[string]string{}
	for pair := range bytes.SplitSeq(body, []byte{':'}) {
		k, v, found := bytes.Cut(pair, []byte{'='})
		k, v = bytes.TrimSpace(k), bytes.TrimSpace(v)
		if !found || !osckv.Key(k) || !osckv.Value(v) {
			continue
		}
		if len(k) > maxProgramKey {
			return r, false
		}
		vals[string(k)] = string(v)
	}
	r = programReport{state: vals["state"], progress: -1}
	if !ValidProgramState(r.state) {
		return r, false
	}
	if id, has := vals["id"]; has {
		if !ValidProgramID(id) {
			return r, false
		}
		r.id = id
	}
	var err bool
	if r.title, err = programText(vals["title"], maxProgramTitleB64, MaxProgramTitle); err {
		return r, false
	}
	if r.msg, err = programText(vals["msg"], maxProgramMsgB64, MaxProgramMsg); err {
		return r, false
	}
	if app := vals["app"]; ValidProgramName(app) {
		r.app = app
	}
	if r.state == wire.ProgramBlocked {
		switch k := vals["kind"]; k {
		case wire.ProgramKindPermission, wire.ProgramKindQuestion, wire.ProgramKindAuth:
			r.kind = k
		}
	}
	if r.state == wire.ProgramWorking || r.state == wire.ProgramBlocked {
		if p, e := strconv.Atoi(vals["progress"]); e == nil && p >= 0 && p <= 100 && digits(vals["progress"]) {
			r.progress = p
		}
	}
	return r, true
}

func digits(s string) bool {
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// ValidProgramName reports whether s is an app: 1–MaxProgramApp of
// [A-Za-z0-9_.+-], as an id segment is.
func ValidProgramName(s string) bool {
	if s == "" || len(s) > MaxProgramApp {
		return false
	}
	for _, c := range []byte(s) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '_', c == '.', c == '+', c == '-':
		default:
			return false
		}
	}
	return true
}

// ValidProgramID reports whether id follows the id grammar: segments of
// [A-Za-z0-9_.+-]{1,32} joined by "/", at most 8 deep and 128 bytes.
func ValidProgramID(id string) bool {
	if len(id) > maxProgramID {
		return false
	}
	n := 0
	for seg := range strings.SplitSeq(id, "/") {
		n++
		if n > maxProgramDepth || len(seg) > maxProgramSegment || !ValidProgramName(seg) {
			return false
		}
	}
	return true
}

// programText decodes a free-text value (standard base64, padding
// optional). bad is true when the report must be discarded: over a limit,
// not base64, not UTF-8, or with a control character. Invisible
// formatting characters (direction overrides, zero widths) are taken out:
// the text is shown outside the terminal.
func programText(v string, maxEncoded, maxDecoded int) (text string, bad bool) {
	if v == "" {
		return "", false
	}
	if len(v) > maxEncoded {
		return "", true
	}
	dec, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "="))
	if err != nil || len(dec) > maxDecoded || !utf8.Valid(dec) {
		return "", true
	}
	var b strings.Builder
	for _, r := range string(dec) {
		switch {
		case unicode.IsControl(r): // C0, DEL and C1
			return "", true
		case unicode.Is(unicode.Cf, r):
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), false
}

// programRecord is a stored record: the report's keys as given (app not
// inherited), when it entered its state, and when it was last updated.
type programRecord struct {
	state, kind, app, title, msg string
	progress                     int
	since                        int64
	updated                      uint64
	// mapped: made from OSC 9;4 progress, not reported with OSC 7501.
	mapped bool
}

// programRecords is the record set of one terminal.
type programRecords struct {
	m   map[string]*programRecord
	seq uint64
	// reported: an OSC 7501 report came since the last full reset; OSC
	// 9;4 no longer maps to the root record.
	reported bool
}

// apply applies a report and reports whether the records changed.
func (s *programRecords) apply(r programReport, now time.Time) bool {
	s.reported = true
	if r.state == ProgramStateClear {
		if r.id == "" {
			return s.removeIf(func(string, *programRecord) bool { return true })
		}
		return s.removeIf(func(id string, _ *programRecord) bool {
			return id == r.id || strings.HasPrefix(id, r.id+"/")
		})
	}
	s.put(r.id, programRecord{state: r.state, kind: r.kind, app: r.app, title: r.title, msg: r.msg, progress: r.progress}, now)
	return true
}

// put replaces the record of id, keeping the time it entered its state
// when the state stays, and makes room past the cap by removing the
// record updated least recently.
func (s *programRecords) put(id string, rec programRecord, now time.Time) {
	if s.m == nil {
		s.m = map[string]*programRecord{}
	}
	old := s.m[id]
	if old != nil && old.state == rec.state {
		rec.since = old.since
	} else {
		rec.since = now.UnixMilli()
	}
	if old == nil && len(s.m) >= maxProgramRecords {
		oldest := ""
		for k, v := range s.m {
			if oldest == "" || v.updated < s.m[oldest].updated {
				oldest = k
			}
		}
		delete(s.m, oldest)
	}
	s.seq++
	rec.updated = s.seq
	s.m[id] = &rec
}

// conEmuProgress maps OSC 9;4 (st 0 remove, 1 progress, 2 error, 3
// indeterminate, 4 paused) to the root record until an OSC 7501 report
// came. Every st but 0 is working: the record shows progress only, so an
// error from 9;4 is no error record that would notify. It reports
// whether the records changed.
func (s *programRecords) conEmuProgress(st, pct int, now time.Time) bool {
	if s.reported {
		return false
	}
	if st == 0 {
		if root := s.m[""]; root != nil && root.mapped {
			delete(s.m, "")
			return true
		}
		return false
	}
	rec := programRecord{state: wire.ProgramWorking, progress: -1, mapped: true}
	switch st {
	case 1, 4:
		if pct >= 0 && pct <= 100 {
			rec.progress = pct
		}
	case 2, 3:
	default:
		return false
	}
	if old := s.m[""]; old != nil && old.mapped && old.state == rec.state && old.progress == rec.progress {
		return false
	}
	s.put("", rec, now)
	return true
}

// promptOrExit drops the working, blocked and idle records: a new shell
// prompt began, or the process attached to the terminal exited.
func (s *programRecords) promptOrExit() bool {
	return s.removeIf(func(_ string, r *programRecord) bool {
		return r.state == wire.ProgramWorking || r.state == wire.ProgramBlocked || r.state == wire.ProgramIdle
	})
}

// seen drops the done and error records: the user came back to the
// session.
func (s *programRecords) seen() bool {
	return s.removeIf(func(_ string, r *programRecord) bool {
		return r.state == wire.ProgramDone || r.state == wire.ProgramError
	})
}

// reset removes every record (RIS) and maps OSC 9;4 again.
func (s *programRecords) reset() bool {
	s.reported = false
	return s.removeIf(func(string, *programRecord) bool { return true })
}

func (s *programRecords) removeIf(f func(string, *programRecord) bool) bool {
	changed := false
	for id, r := range s.m {
		if f(id, r) {
			delete(s.m, id)
			changed = true
		}
	}
	return changed
}

// sessionState is the session state the reported records make (""
// none): a blocked record makes the session wait for the user
// (permission and auth: needs_approval, else waiting_input), a working
// one makes it work, and records at rest (idle, done, error) make it idle.
// Records mapped from OSC 9;4 make none.
func (s *programRecords) sessionState() string {
	state := ""
	rank := func(st string) int {
		switch st {
		case wire.StateNeedsApproval:
			return 4
		case wire.StateWaitingInput:
			return 3
		case wire.StateWorking:
			return 2
		case wire.StateIdle:
			return 1
		}
		return 0
	}
	for _, r := range s.m {
		if r.mapped {
			continue
		}
		st := wire.StateIdle
		switch r.state {
		case wire.ProgramWorking:
			st = wire.StateWorking
		case wire.ProgramBlocked:
			st = wire.StateWaitingInput
			if r.kind == wire.ProgramKindPermission || r.kind == wire.ProgramKindAuth {
				st = wire.StateNeedsApproval
			}
		}
		if rank(st) > rank(state) {
			state = st
		}
	}
	return state
}

// status is the records as the session shows them (nil: none).
func (s *programRecords) status() *wire.ProgramStatus {
	if len(s.m) == 0 {
		return nil
	}
	p := &wire.ProgramStatus{}
	for id := range s.m {
		r := s.record(id)
		if id == "" {
			p.Root = &r
		} else {
			p.Children = append(p.Children, r)
		}
	}
	slices.SortFunc(p.Children, func(a, b wire.StatusRecord) int {
		if d := programRank(a.State) - programRank(b.State); d != 0 {
			return d
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(p.Children) > wire.MaxProgramChildren {
		p.Children = p.Children[:wire.MaxProgramChildren]
	}
	return p
}

// programRank orders the records shown: those that need the user first.
func programRank(state string) int {
	switch state {
	case wire.ProgramBlocked:
		return 0
	case wire.ProgramError:
		return 1
	case wire.ProgramDone:
		return 2
	case wire.ProgramWorking:
		return 3
	}
	return 4
}

// record is the wire form of the record of id, its app inherited from the
// nearest ancestor that has one.
func (s *programRecords) record(id string) wire.StatusRecord {
	r := s.m[id]
	out := wire.StatusRecord{ID: id, State: r.state, Kind: r.kind, App: r.app, Title: r.title, Msg: r.msg, Since: r.since}
	if r.progress >= 0 {
		out.Progress = new(r.progress)
	}
	for anc := id; out.App == "" && anc != ""; {
		if i := strings.LastIndexByte(anc, '/'); i >= 0 {
			anc = anc[:i]
		} else {
			anc = ""
		}
		if a := s.m[anc]; a != nil {
			out.App = a.app
		}
	}
	return out
}
