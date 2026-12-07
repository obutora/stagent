package osc7577

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The examples of the specification ("Valid reports"): token
// dummy-token-replace-me, time 1795543200, each mac the real hash.
const (
	specToken = "dummy-token-replace-me"
	specTime  = 1795543200
	nvimBody  = "pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b"
	clearBody = "pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93"
	lazyBody  = "pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1"
	wrapBody  = "pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65"
)

var specNow = time.Unix(specTime, 0)

// signed builds a report body from its keys with the right mac for token.
func signed(keys, token string) string {
	sum := sha256.Sum256([]byte(keys + ":" + token))
	return keys + ":mac=" + hex.EncodeToString(sum[:])
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestSpecExamplesAreAccepted(t *testing.T) {
	cases := []struct {
		body string
		want Report
	}{
		{nvimBody, Report{PID: 74877, Time: specTime, Argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}}},
		{clearBody, Report{PID: 74877, Time: specTime, Clear: true}},
		{lazyBody, Report{PID: 74877, Time: specTime, Argv: []string{"lazygit"}, Cwd: "/home/user/src/project"}},
		{wrapBody, Report{PID: 90412, Time: specTime, Argv: []string{"resume-wrap", "ssh", "devbox"}}},
	}
	for _, c := range cases {
		r := NewReader(specToken)
		got, out := r.Read([]byte(c.body), specNow)
		if out != Accepted {
			t.Fatalf("%s: outcome %v, want accepted", c.body, out)
		}
		if got.PID != c.want.PID || got.Time != c.want.Time || got.Clear != c.want.Clear ||
			got.Cwd != c.want.Cwd || !slices.Equal(got.Argv, c.want.Argv) {
			t.Fatalf("%s: report %+v, want %+v", c.body, got, c.want)
		}
	}
}

// The specification's invalid reports: an ignored one has no owner to
// clear, a rejected one names its owner.
func TestSpecInvalidReports(t *testing.T) {
	T := strconv.Itoa(specTime)
	cases := []struct {
		name string
		body string
		want Outcome
	}{
		{"mac does not match", "pid=74877:time=" + T + ":argv=bnZpbQ==:mac=" + strings.Repeat("0", 64), Ignored},
		{"no mac", "pid=74877:time=" + T + ":argv=bnZpbQ==", Ignored},
		{"mac not last", "mac=" + strings.Repeat("0", 64) + ":pid=74877:time=" + T + ":argv=bnZpbQ==", Ignored},
		{"time too far", signed("pid=74877:time=1000000000:argv=bnZpbQ==", specToken), Ignored},
		{"no time", signed("pid=74877:argv=bnZpbQ==", specToken), Ignored},
		{"time too large", signed("pid=74877:time=99999999999999999999:argv=bnZpbQ==", specToken), Ignored},
		{"wrong token", signed("pid=74877:time="+T+":argv=bnZpbQ==", "another-token-of-22-chars"), Ignored},
		{"reserved query", "?", Ignored},
		{"relative program", signed("pid=74877:time="+T+":argv=Li9ydW4uc2g=", specToken), Rejected},
		{"argv and clear", signed("pid=74877:time="+T+":argv=bnZpbQ==:clear=1", specToken), Rejected},
		{"relative cwd", signed("pid=74877:time="+T+":argv=bnZpbQ==:cwd=cHJvamVjdA==", specToken), Rejected},
		{"needs an unknown key", signed("pid=74877:time="+T+":argv=bnZpbQ==:need=later", specToken), Rejected},
		{"empty argv", signed("pid=74877:time="+T+":argv=", specToken), Rejected},
		{"program starts with -", signed("pid=74877:time="+T+":argv="+b64("-x"), specToken), Rejected},
		{"repeated key", signed("pid=74877:time="+T+":argv=bnZpbQ==:argv=bnZpbQ==", specToken), Rejected},
		{"malformed pair", signed("pid=74877:time="+T+":argv=bnZpbQ==:junk", specToken), Rejected},
		{"value out of its set", signed("pid=74877:time="+T+":argv=bnZpbQ==:x=a;b", specToken), Rejected},
		{"wrong padding", signed("pid=74877:time="+T+":argv=bnZpbQ=", specToken), Rejected},
		{"control character", signed("pid=74877:time="+T+":argv=bnZpbQ==,"+b64("a\nb"), specToken), Rejected},
		{"C1 control", signed("pid=74877:time="+T+":argv=bnZpbQ==,"+b64("a\u0085b"), specToken), Rejected},
		{"not UTF-8", signed("pid=74877:time="+T+":argv=bnZpbQ==,"+base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe}), specToken), Rejected},
		{"clear not 1", signed("pid=74877:time="+T+":clear=2", specToken), Rejected},
		{"no pid", signed("time="+T+":argv=bnZpbQ==", specToken), Rejected},
		{"pid 0", signed("pid=0:time="+T+":argv=bnZpbQ==", specToken), Rejected},
	}
	for _, c := range cases {
		r := NewReader(specToken)
		if _, out := r.Read([]byte(c.body), specNow); out != c.want {
			t.Errorf("%s: outcome %v, want %v", c.name, out, c.want)
		}
	}
}

// A rejected report names its owner, whose records go; one whose pid is
// unusable has none.
func TestRejectedReportOwner(t *testing.T) {
	T := strconv.Itoa(specTime)
	r := NewReader(specToken)
	got, out := r.Read([]byte(signed("pid=74877:time="+T+":argv=Li9ydW4uc2g=", specToken)), specNow)
	if out != Rejected || got.PID != 74877 {
		t.Fatalf("relative program: %v, owner %d", out, got.PID)
	}
	got, out = r.Read([]byte(signed("pid=99999999999999999999:time="+T+":argv=bnZpbQ==", specToken)), specNow)
	if out != Rejected || got.PID != 0 {
		t.Fatalf("huge pid: %v, owner %d", out, got.PID)
	}
}

// Optional padding may be left out; the time may be up to the window off
// the clock either way.
func TestUnpaddedAndWithinWindow(t *testing.T) {
	r := NewReader(specToken)
	body := signed("pid=7:time="+strconv.Itoa(specTime-59)+":argv=bnZpbQ,LVM", specToken)
	got, out := r.Read([]byte(body), specNow)
	if out != Accepted || !slices.Equal(got.Argv, []string{"nvim", "-S"}) {
		t.Fatalf("unpadded: %v %+v", out, got)
	}
	ahead := signed("pid=8:time="+strconv.Itoa(specTime+60)+":clear=1", specToken)
	if _, out := r.Read([]byte(ahead), specNow); out != Accepted {
		t.Fatalf("60 s ahead: %v", out)
	}
	late := signed("pid=9:time="+strconv.Itoa(specTime-61)+":clear=1", specToken)
	if _, out := r.Read([]byte(late), specNow); out != Ignored {
		t.Fatalf("61 s behind: %v", out)
	}
}

// A report older than the last one accepted for its pid is ignored (an
// earlier report must not replace a later one inside the window); another
// pid's is not affected.
func TestEarlierReportOfSamePidIgnored(t *testing.T) {
	r := NewReader(specToken)
	later := signed("pid=5:time="+strconv.Itoa(specTime)+":argv=bnZpbQ==", specToken)
	earlier := signed("pid=5:time="+strconv.Itoa(specTime-10)+":clear=1", specToken)
	other := signed("pid=6:time="+strconv.Itoa(specTime-10)+":clear=1", specToken)
	if _, out := r.Read([]byte(later), specNow); out != Accepted {
		t.Fatalf("later: %v", out)
	}
	if _, out := r.Read([]byte(earlier), specNow); out != Ignored {
		t.Fatalf("earlier of the same pid: %v", out)
	}
	if _, out := r.Read([]byte(other), specNow); out != Accepted {
		t.Fatalf("earlier of another pid: %v", out)
	}
}

// The limits: a report within the specification's minimums (2048 bytes,
// 64 elements) is accepted; one over this reader's limits is rejected.
func TestLimits(t *testing.T) {
	T := strconv.Itoa(specTime)
	elems := func(n int) string {
		parts := make([]string, n)
		parts[0] = b64("prog")
		for i := 1; i < n; i++ {
			parts[i] = b64("a")
		}
		return strings.Join(parts, ",")
	}
	r := NewReader(specToken)
	if _, out := r.Read([]byte(signed("pid=1:time="+T+":argv="+elems(64), specToken)), specNow); out != Accepted {
		t.Fatalf("64 elements: %v", out)
	}
	if _, out := r.Read([]byte(signed("pid=2:time="+T+":argv="+elems(129), specToken)), specNow); out != Rejected {
		t.Fatalf("129 elements: %v", out)
	}
	// The whole sequence is "ESC ] 7577 ;", the body and "ESC \".
	seq := func(body string) int { return len("\x1b]7577;") + len(body) + len("\x1b\\") }
	long := func(k int) string {
		return signed("pid=3:time="+T+":argv="+b64("prog")+","+b64(strings.Repeat("a", k)), specToken)
	}
	k := 1000
	for seq(long(k+1)) <= 2048 {
		k++
	}
	if body := long(k); seq(body) > 2048 || seq(body) < 2040 {
		t.Fatalf("test body %d bytes", seq(body))
	} else if _, out := r.Read([]byte(body), specNow); out != Accepted {
		t.Fatalf("%d bytes: %v", seq(body), out)
	}
	for seq(long(k)) <= 4096 {
		k++
	}
	if _, out := r.Read([]byte(long(k)), specNow); out != Rejected {
		t.Fatalf("%d bytes: %v", seq(long(k)), out)
	}
}

// A token is fresh, random and of the specification's form.
func TestNewToken(t *testing.T) {
	a, b := NewToken(), NewToken()
	form := regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)
	if !form.MatchString(a) || !form.MatchString(b) || a == b {
		t.Fatalf("tokens %q %q", a, b)
	}
}
