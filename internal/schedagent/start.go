package schedagent

import (
	"github.com/obutora/stagent/internal/wire"
)

// unsure marks a mode whose scope cannot be told: a model decides what
// runs without asking (auto, Codex's automatic review), or it depends on
// what else is on offer (claude's plan).
const unsure = "unsure"

// startFlags are the options that tell how an agent starts beyond those
// flagPermission reads for a delegation's parent: by harness and option,
// the scope of each value ("" for an option without one).
var startFlags = map[string]map[string]map[string]string{
	wire.HarnessClaude: {
		"--permission-mode": {
			"default": wire.PermissionRead, "manual": wire.PermissionRead, "dontAsk": wire.PermissionRead,
			"auto": unsure, "plan": unsure,
		},
	},
	wire.HarnessCodex: {
		"--sandbox":        {"read-only": wire.PermissionRead},
		"-s":               {"read-only": wire.PermissionRead},
		"--approve-for-me": {"": unsure},
	},
	wire.HarnessOmp: {
		"--approval-mode": {"always-ask": wire.PermissionRead, "always-ask-cached": wire.PermissionRead},
		"--yolo":          {"": wire.PermissionAll},
		"--auto-approve":  {"": wire.PermissionAll},
	},
	// Pi runs every tool call without asking; one started with fewer
	// tools may have none that writes.
	wire.HarnessPi: {
		"--tools": {"": unsure}, "-t": {"": unsure},
		"--exclude-tools": {"": unsure}, "-xt": {"": unsure},
		"--no-tools": {"": unsure}, "-nt": {"": unsure},
		"--no-builtin-tools": {"": unsure}, "-nbt": {"": unsure},
	},
	wire.HarnessCopilot: {
		"--allow-all":         {"": wire.PermissionAll},
		"--yolo":              {"": wire.PermissionAll},
		"--allow-all-tools":   {"": wire.PermissionAll},
		"--assisted-approval": {"": unsure},
	},
	wire.HarnessQwen: {
		"--yolo": {"": wire.PermissionAll},
		"-y":     {"": wire.PermissionAll},
		"--approval-mode": {
			"plan": wire.PermissionRead, "default": wire.PermissionRead,
			"auto-edit": wire.PermissionWrite, "yolo": wire.PermissionAll, "auto": unsure,
		},
	},
	wire.HarnessOpenCode: {
		"--auto":                         {"": wire.PermissionAll},
		"--yolo":                         {"": wire.PermissionAll},
		"--dangerously-skip-permissions": {"": wire.PermissionAll},
	},
	wire.HarnessGrok: {
		"--always-approve": {"": wire.PermissionAll},
		"--yolo":           {"": wire.PermissionAll},
		"--permission-mode": {
			"default": wire.PermissionRead, "plan": wire.PermissionRead, "dontAsk": wire.PermissionRead,
			"acceptEdits": wire.PermissionWrite, "bypassPermissions": wire.PermissionAll, "auto": unsure,
		},
	},
	// Its settings (toolPermission always-proceed) are stronger than its
	// --mode, so only this flag tells.
	wire.HarnessAntigravity: {
		"--dangerously-skip-permissions": {"": wire.PermissionAll},
	},
}

// StartPermission is what an interactive agent of harness h may do without
// asking, as its command line tells. Unlike PermissionOf, no flag is not
// read: a setting may give anything (and omp's default runs everything), so
// the result is then the zero value, "cannot tell". Of several flags the
// one that gives the most counts (outweighs).
func StartPermission(h string, argv []string) wire.SessionPermission {
	scope, mode := "", ""
	eachFlag(argv, func(name, value string) {
		p, valued := flagPermission(h, name, value)
		if p == "" {
			values := startFlags[h][name]
			if p = values[""]; p == "" {
				p, valued = values[value], true
			}
		}
		if p == "" || scope != "" && !outweighs(h, p, scope) {
			return
		}
		if scope, mode = p, name; valued {
			mode += " " + value
		}
	})
	switch {
	case h == wire.HarnessPi && scope == "":
		return wire.SessionPermission{Scope: wire.PermissionAll, Source: wire.PermissionFromHarness}
	case scope == "":
		return wire.SessionPermission{}
	case mode == planMode && OffersBypass(argv):
		scope, mode = wire.PermissionAll, offerBypass
	case scope == unsure:
		scope = ""
	}
	return wire.SessionPermission{Scope: scope, Source: wire.PermissionFromArgv, Mode: mode}
}

// outweighs reports whether a flag that gives p counts over one that gave
// scope. A scope that is told beats one that is not, but for Codex, whose
// automatic review answers for the user in any sandbox: only running without
// one gives more (codexTurn.permission says the same of a running turn).
func outweighs(h, p, scope string) bool {
	switch {
	case h == wire.HarnessCodex && p == unsure:
		return scope != wire.PermissionAll
	case h == wire.HarnessCodex && scope == unsure:
		return p == wire.PermissionAll
	case p == unsure:
		return false
	}
	return scope == unsure || Exceeds(p, scope)
}

const (
	planMode    = "--permission-mode plan"
	offerBypass = "--allow-dangerously-skip-permissions"
)

// OffersBypass: claude was started with bypassPermissions among the modes
// Shift+Tab goes through. Its plan mode then runs commands and edits files
// without asking (code.claude.com/docs/en/permission-modes).
func OffersBypass(argv []string) bool {
	offered := PermissionOf(wire.HarnessClaude, argv) == wire.PermissionAll
	eachFlag(argv, func(name, _ string) { offered = offered || name == offerBypass })
	return offered
}
