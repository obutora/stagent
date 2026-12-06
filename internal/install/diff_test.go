package install

import (
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

func TestPlanShowsDiffAndWritesNothing(t *testing.T) {
	te := newTestEnv(t, "linux")
	const orig = "{\n  \"model\": \"opus\"\n}\n"
	writeFile(t, te.claudeSettings(), orig)
	r := te.integrate(t, integrateOpts{harness: []string{wire.HarnessClaude, wire.HarnessOmp}})
	if r.Applied {
		t.Fatal("plan reported applied")
	}
	if got := strings.Join(changeIDs(r.Changes), ","); got != "claude,claude-mcp,omp" {
		t.Fatalf("changes = %s", got)
	}
	c := r.Changes[0]
	if c.Action != "modify" || !strings.HasPrefix(c.Diff, "--- "+te.claudeSettings()+"\n+++ ") ||
		!strings.Contains(c.Diff, "\n-  \"model\": \"opus\"\n+  \"model\": \"opus\",\n+  \"hooks\": {\n") ||
		!strings.Contains(c.Diff, "hook claude || true") {
		t.Fatalf("claude diff:\n%s", c.Diff)
	}
	if o := r.Changes[2]; o.Action != "create" || !strings.Contains(o.Diff, "+"+extensionMarker) {
		t.Fatalf("omp change: %+v", o)
	}
	if readFile(t, te.claudeSettings()) != orig || exists(te.ompExtension()) || exists(te.claudeJSON()) || exists(te.l.Manifest) {
		t.Fatal("plan wrote to disk")
	}
}
