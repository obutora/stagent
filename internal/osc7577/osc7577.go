// Package osc7577 reads reports of the Program Resume Protocol (OSC 7577,
// https://www.superlogical.com/rex/docs/build/program-resume): a program
// running in a kept shell tells the terminal the command that brings it
// back after a restart. The holder gives the first process of its
// pseudo-terminal a fresh token (EnvToken) and reads the reports in the
// program's output with a Reader, which checks the mac and the time and
// parses the body strictly. Whether to trust the command is not decided
// here (resumerules).
package osc7577

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/osckv"
)

// EnvToken is the environment variable that carries the token, and tells a
// program that the terminal reads its reports.
const EnvToken = "OSC7577_TOKEN"

// Limits. The specification's minimums are 2048 bytes and 64 elements; a
// report over these is rejected.
const (
	// MaxLen bounds the whole sequence, "ESC ] 7577 ;" and the terminator
	// included.
	MaxLen = 4096
	// MaxArgv bounds the elements of argv.
	MaxArgv = 128
	// Window is how far a report's time may be off the clock.
	Window = 60 * time.Second
)

// sequenceOverhead is "ESC ] 7577 ;" and the longest terminator (ESC \).
const sequenceOverhead = len("\x1b]7577;") + len("\x1b\\")

// Outcome is what became of a report.
type Outcome int

const (
	// Ignored: no effect at all (its mac or time failed, or it was not
	// a report): nothing may change.
	Ignored Outcome = iota
	// Rejected: it passed the mac and the time but is not accepted; the
	// records of its owner (Report.PID, 0 when unusable) go.
	Rejected
	// Accepted: the report is a record to keep (or a clear).
	Accepted
)

func (o Outcome) String() string {
	switch o {
	case Rejected:
		return "rejected"
	case Accepted:
		return "accepted"
	}
	return "ignored"
}

// Report is a report that passed the mac and the time. PID is the owner;
// Argv the resume command (nil with Clear); Cwd the directory it named
// ("" when none); Time its time in unix seconds.
type Report struct {
	PID   int
	Time  int64
	Argv  []string
	Cwd   string
	Clear bool
}

// NewToken returns a fresh token: 32 characters of [A-Za-z0-9_-] (192
// random bits).
func NewToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Reader reads the reports of one terminal: its token, and the time of the
// last report accepted per pid. It is not safe for concurrent use.
type Reader struct {
	token string
	last  map[int]int64
}

// NewReader returns a Reader of the reports made with token.
func NewReader(token string) *Reader {
	return &Reader{token: token, last: map[int]int64{}}
}

// implemented are the keys this reader knows, which `need` may name.
var implemented = map[string]bool{"pid": true, "time": true, "mac": true, "argv": true, "cwd": true, "clear": true, "need": true}

// Read checks body, the bytes between "ESC ] 7577 ;" and the terminator,
// at now.
func (r *Reader) Read(body []byte, now time.Time) (Report, Outcome) {
	const macKey = ":mac="
	n := len(body)
	if n < len(macKey)+64 || string(body[n-64-len(macKey):n-64]) != macKey {
		return Report{}, Ignored
	}
	mac := body[n-64:]
	for _, c := range mac {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return Report{}, Ignored
		}
	}
	keys := body[:n-64-len(macKey)]
	h := sha256.New()
	h.Write(keys)
	h.Write([]byte{':'})
	h.Write([]byte(r.token))
	want := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(want), mac) != 1 {
		return Report{}, Ignored
	}
	pairs := strings.Split(string(keys), ":")
	at, ok := timeOf(pairs)
	if !ok {
		return Report{}, Ignored
	}
	if d := now.Unix() - at; d > int64(Window/time.Second) || -d > int64(Window/time.Second) {
		return Report{}, Ignored
	}
	rep := Report{Time: at}
	seen := map[string]bool{}
	values := map[string]string{}
	bad := n+sequenceOverhead > MaxLen
	for _, p := range pairs {
		k, v, found := strings.Cut(p, "=")
		if !found || !osckv.Key(k) || !osckv.Value(v) || seen[k] {
			bad = true
			continue
		}
		seen[k] = true
		values[k] = v
	}
	if v, ok := values["pid"]; ok {
		if pid, err := strconv.Atoi(v); err == nil && pid > 0 && v[0] != '0' {
			rep.PID = pid
		} else {
			bad = true
		}
	} else {
		bad = true
	}
	if rep.PID != 0 && at < r.last[rep.PID] {
		return Report{}, Ignored
	}
	if v, ok := values["need"]; ok {
		for name := range strings.SplitSeq(v, ",") {
			if !implemented[name] {
				bad = true
			}
		}
	}
	argv, hasArgv := values["argv"]
	clear, hasClear := values["clear"]
	switch {
	case hasArgv == hasClear:
		bad = true
	case hasClear:
		rep.Clear = true
		bad = bad || clear != "1"
	default:
		elems := strings.Split(argv, ",")
		if len(elems) > MaxArgv {
			bad = true
			break
		}
		for i, e := range elems {
			s, ok := decode(e)
			if !ok || i == 0 && !validProgram(s) {
				bad = true
				break
			}
			rep.Argv = append(rep.Argv, s)
		}
	}
	if v, ok := values["cwd"]; ok {
		s, ok := decode(v)
		if !ok || !strings.HasPrefix(s, "/") {
			bad = true
		}
		rep.Cwd = s
	}
	if bad {
		return Report{PID: rep.PID}, Rejected
	}
	r.last[rep.PID] = at
	return rep, Accepted
}

// timeOf finds the time key among pairs (the first one; a repeated key
// rejects the report later).
func timeOf(pairs []string) (int64, bool) {
	for _, p := range pairs {
		if v, ok := strings.CutPrefix(p, "time="); ok {
			if v == "" || v[0] < '1' || v[0] > '9' {
				return 0, false
			}
			t, err := strconv.ParseInt(v, 10, 64)
			return t, err == nil
		}
	}
	return 0, false
}

// decode reads one base64 element (padding optional, correct when
// present) into UTF-8 text without control characters.
func decode(e string) (string, bool) {
	enc := base64.RawStdEncoding
	if strings.HasSuffix(e, "=") {
		enc = base64.StdEncoding
	}
	b, err := enc.DecodeString(e)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	s := string(b)
	for _, r := range s {
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return "", false
		}
	}
	return s, true
}

// validProgram: the first element is an absolute path or a bare command
// name (no /, no \, no drive letter, not starting with -).
func validProgram(s string) bool {
	if strings.HasPrefix(s, "/") {
		return true
	}
	if s == "" || s[0] == '-' || strings.ContainsAny(s, `/\`) {
		return false
	}
	return !(len(s) >= 2 && s[1] == ':' && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z'))
}
