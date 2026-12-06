package install

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/wire"
)

// integrate registers `stagent mcp` with Claude Code (user scope in
// ~/.claude.json, keeping what else is there) and removal takes it out
// again; a server of the user's under that name stays.
func TestClaudeMCPServerRoundTrip(t *testing.T) {
	te := newTestEnv(t, "linux")
	before := "{\n  \"numStartups\": 3,\n  \"mcpServers\": {\n    \"other\": {\n      \"command\": \"x\"\n    }\n  }\n}\n"
	writeFile(t, te.claudeJSON(), before)
	te.integrate(t, integrateOpts{apply: true, harness: []string{wire.HarnessClaude}})
	var f struct {
		NumStartups int `json:"numStartups"`
		MCPServers  map[string]struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, te.claudeJSON())), &f); err != nil {
		t.Fatal(err)
	}
	s := f.MCPServers[mcpServerName]
	if f.NumStartups != 3 || f.MCPServers["other"].Command != "x" || s.Type != "stdio" || s.Command != te.l.Bin || len(s.Args) != 1 || s.Args[0] != "mcp" {
		t.Fatalf(".claude.json: %+v", f)
	}
	te.integrate(t, integrateOpts{apply: true, remove: []string{wire.HarnessClaude}})
	if got := readFile(t, te.claudeJSON()); got != before {
		t.Fatalf("after remove:\n%s", got)
	}

	theirs := "{\n  \"mcpServers\": {\n    \"stagent\": {\n      \"command\": \"/opt/their/stagent\"\n    }\n  }\n}\n"
	writeFile(t, te.claudeJSON(), theirs)
	te.integrate(t, integrateOpts{apply: true, harness: []string{wire.HarnessClaude}})
	if got := readFile(t, te.claudeJSON()); got != theirs {
		t.Fatalf("the user's server was replaced:\n%s", got)
	}
}

// integrate registers `stagent mcp` in Codex's config.toml as a table of
// its own, and removal leaves the file as it was.
func TestCodexMCPServerRoundTrip(t *testing.T) {
	te := newTestEnv(t, "linux")
	writeFile(t, te.codexConfig(), codexConfigBefore)
	te.integrate(t, integrateOpts{apply: true, harness: []string{wire.HarnessCodex}})
	cfg := readFile(t, te.codexConfig())
	if want := codexMCPBlock(te); !strings.HasSuffix(cfg, want) {
		t.Fatalf("config.toml:\n%s\nwant it to end with:\n%s", cfg, want)
	}
	te.integrate(t, integrateOpts{apply: true, remove: []string{wire.HarnessCodex}})
	if got := readFile(t, te.codexConfig()); got != codexConfigBefore {
		t.Fatalf("after remove:\n%s\nwant:\n%s", got, codexConfigBefore)
	}
}

// codexMCPBlock is our server's table as integrate appends it.
func codexMCPBlock(te *testEnv) string {
	return "\n[mcp_servers.stagent]\ncommand = " + tomlString(te.l.Bin) + "\nargs = [\"mcp\"]\n"
}

// Windows takes no delegation requests: no MCP server is registered.
func TestNoMCPServerOnWindows(t *testing.T) {
	te := newTestEnv(t, "windows")
	te.l.Bin = `C:\Users\u\.ssh-term\agent\bin\stagent.exe`
	r := te.integrate(t, integrateOpts{harness: []string{wire.HarnessClaude, wire.HarnessCodex}})
	for _, c := range r.Changes {
		if c.ID == claudeMCPID || c.ID == codexMCPID {
			t.Fatalf("change %s on Windows", c.ID)
		}
	}
}
