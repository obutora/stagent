package install

import (
	"slices"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// stagent's MCP server (`stagent mcp`, ADR 0030) registered with Claude
// Code (user scope: mcpServers of ~/.claude.json) and Codex
// ([mcp_servers.stagent] of ~/.codex/config.toml), so their agents can ask
// for a delegation from inside their sandbox. Not on Windows, where the
// daemon takes no delegation requests.

const (
	mcpServerName = "stagent"
	claudeMCPID   = "claude-mcp"
	codexMCPID    = "codex-mcp"
	// codexMCPTable is the TOML table of our server.
	codexMCPTable = "mcp_servers." + mcpServerName
)

// declinable maps the changes `integrate --decline` can leave out to their
// harness: the MCP servers, since handing an agent the power to ask for
// work is the user's call (ADR 0030).
var declinable = map[string]string{claudeMCPID: wire.HarnessClaude, codexMCPID: wire.HarnessCodex}

// declinableIDs are the keys of declinable, for --decline / --undecline.
var declinableIDs = []string{claudeMCPID, codexMCPID}

// mcpServed: the host takes delegation requests.
func (e *env) mcpServed() bool { return wire.DelegationServedOn(e.goos) }

func (e *env) claudeJSON() string { return e.home(".claude.json") }

// claudeMCPTarget is mcpServers.stagent of ~/.claude.json.
func (e *env) claudeMCPTarget() *target {
	path := e.claudeJSON()
	ours := func(n *jnode) bool {
		cmd, _ := n.get("command").str()
		return isOurCommand(cmd)
	}
	return &target{
		id: claudeMCPID, path: path, mode: 0o600,
		identify: `mcpServers.` + mcpServerName + `.command contains "` + binMarker + `"`,
		add: func(cur []byte) (addResult, error) {
			d, err := parseJSONDoc(cur)
			if err != nil {
				return addResult{}, unmanagedFile(path + " is not valid JSON; left unchanged")
			}
			servers := d.root.get("mcpServers")
			var created []string
			if servers == nil {
				servers = jObj()
				d.root.set("mcpServers", servers)
				created = append(created, "mcpServers")
			}
			// The user's own server of that name stays, as does ours
			// with this binary.
			if old := servers.get(mcpServerName); old != nil {
				if cmd, _ := old.get("command").str(); !isOurCommand(cmd) || cmd == e.l.Bin {
					return addResult{after: cur}, nil
				}
			}
			servers.set(mcpServerName, jObj("type", jStr("stdio"), "command", jStr(e.l.Bin), "args", jArr(jStr("mcp"))))
			return addResult{after: d.encode(), containers: created, summary: "register stagent's MCP server (delegate_task, delegation_status) with Claude Code"}, nil
		},
		remove: func(cur []byte, rec *ConfigEntry) ([]byte, error) {
			d, err := parseJSONDoc(cur)
			if err != nil {
				return nil, unmanagedFile(path + " is not valid JSON; left unchanged")
			}
			servers := d.root.get("mcpServers")
			if s := servers.get(mcpServerName); s == nil || !ours(s) {
				return cur, nil
			}
			servers.del(mcpServerName)
			if len(servers.keys) == 0 && rec != nil && slices.Contains(rec.CreatedContainers, "mcpServers") {
				d.root.del("mcpServers")
			}
			if rec != nil && rec.Created && len(d.root.keys) == 0 {
				return nil, nil
			}
			return d.encode(), nil
		},
		present: func(cur []byte) string {
			d, err := parseJSONDoc(cur)
			if err != nil {
				return ""
			}
			if s := d.root.get("mcpServers").get(mcpServerName); s != nil && ours(s) {
				return "stagent MCP server"
			}
			return ""
		},
	}
}

// codexMCPTarget is [mcp_servers.stagent] of ~/.codex/config.toml.
func (e *env) codexMCPTarget() *target {
	path := e.codexConfig()
	// ours: the table is there (found), with our command (mine).
	ours := func(d *tomlDoc) (found, mine bool) {
		i, end := d.table(codexMCPTable)
		if i < 0 {
			return false, false
		}
		k := d.findKey("command", i+1, end)
		return true, k >= 0 && isOurCommand(d.lines[k].text())
	}
	lines := []string{
		"[" + codexMCPTable + "]",
		"command = " + tomlString(e.l.Bin),
		`args = ["mcp"]`,
	}
	return &target{
		id: codexMCPID, path: path, mode: 0o600,
		identify: `[` + codexMCPTable + `] command contains "` + binMarker + `"`,
		add: func(cur []byte) (addResult, error) {
			d := parseTOMLLines(cur)
			// The user's own server of that name stays, as does ours with
			// this binary; ours with another is written again.
			found, mine := ours(d)
			switch {
			case found && (!mine || strings.Contains(string(cur), lines[1])):
				return addResult{after: cur}, nil
			case found:
				removeTables(d, map[string]bool{codexMCPTable: true})
			}
			at := len(d.lines)
			texts := lines
			if at > 0 {
				texts = append([]string{""}, lines...)
			}
			d.insert(at, texts...)
			return addResult{after: d.bytes(), summary: "register stagent's MCP server (delegate_task, delegation_status) with Codex"}, nil
		},
		remove: func(cur []byte, _ *ConfigEntry) ([]byte, error) {
			d := parseTOMLLines(cur)
			if _, mine := ours(d); !mine {
				return cur, nil
			}
			removeTables(d, map[string]bool{codexMCPTable: true})
			return d.bytes(), nil
		},
		present: func(cur []byte) string {
			if _, mine := ours(parseTOMLLines(cur)); mine {
				return "stagent MCP server"
			}
			return ""
		},
	}
}
