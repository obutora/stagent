// Package limitstop tells, from the end of a harness's conversation
// record, that the agent's last turn stopped on a limit window (上限で止まった
// agent, #2101): the account's own limit refused the model call, and only
// the window's reset lets the agent go on. A server's passing rate limit,
// spend limits, credits and overage are not limit stops: no reset time
// ends them.
//
// What each harness writes (PROTOCOL.md "Resume at reset"):
//
//   - Claude Code: a synthetic assistant line, isApiErrorMessage, apiError
//     usage_limit_reached, apiErrorParams.rate_limit_info {rateLimitType,
//     resetsAt (unix s)}; the window is named.
//   - Codex: event_msg task_complete (turn_complete) whose
//     error.codex_error_info is usage_limit_exceeded; the windows are those
//     at 100% in the token_count rate_limits before it.
//   - omp: the assistant message with stopReason error and the UsageLimit
//     bit in errorId; only the provider is told.
//   - Antigravity CLI: an ERROR_MESSAGE step saying the quota ran out; only
//     the model of the reply before it is told.
package limitstop

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

// Stop is a limit stop as the record tells it.
type Stop struct {
	// Windows are the windows that ran out, with their reset, when the
	// record names them (Claude Code, Codex).
	Windows []usage.Window
	// Provider is omp's provider of the refused reply ("anthropic",
	// "openai-codex"): the account whose windows ran out.
	Provider string
	// Model is the model Antigravity CLI ran last: it names the quota
	// group whose windows ran out.
	Model string
}

// eachLineBack calls f with the complete lines of tail, newest first, until
// it returns false. A first line cut by where the tail began is skipped (it
// does not parse).
func eachLineBack(tail []byte, f func(line []byte) bool) {
	for len(tail) > 0 {
		i := bytes.LastIndexByte(tail[:len(tail)-1], '\n')
		line := bytes.TrimSpace(tail[i+1:])
		tail = tail[:i+1]
		if len(line) > 0 && !f(line) {
			return
		}
		if i < 0 {
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Claude Code

type claudeLine struct {
	Type           string          `json:"type"`
	IsAPIError     bool            `json:"isApiErrorMessage"`
	APIError       string          `json:"apiError"`
	APIErrorParams json.RawMessage `json:"apiErrorParams"`
	Message        struct {
		APIError       string          `json:"apiError"`
		APIErrorParams json.RawMessage `json:"apiErrorParams"`
	} `json:"message"`
}

// Claude reads the end of a Claude Code transcript: its last user or
// assistant line is the API error of a limit the account reached, with a
// window of five_hour, seven_day or seven_day_<model> and its reset.
func Claude(tail []byte) (Stop, bool) {
	var out Stop
	var hit bool
	eachLineBack(tail, func(line []byte) bool {
		var l claudeLine
		if json.Unmarshal(line, &l) != nil || l.Type != "user" && l.Type != "assistant" {
			return true
		}
		apiErr, params := l.APIError, l.APIErrorParams
		if apiErr == "" {
			apiErr, params = l.Message.APIError, l.Message.APIErrorParams
		}
		if !l.IsAPIError || apiErr != "usage_limit_reached" {
			return false
		}
		var p struct {
			Info struct {
				Type     string  `json:"rateLimitType"`
				ResetsAt float64 `json:"resetsAt"`
			} `json:"rate_limit_info"`
		}
		if json.Unmarshal(params, &p) != nil || p.Info.ResetsAt <= 0 || !timedWindow(p.Info.Type) {
			return false
		}
		reset := int64(p.Info.ResetsAt * 1000)
		if p.Info.ResetsAt >= 1e12 {
			reset = int64(p.Info.ResetsAt)
		}
		out, hit = Stop{Windows: []usage.Window{{ID: p.Info.Type, ResetsAt: reset}}}, true
		return false
	})
	return out, hit
}

// timedWindow reports whether id is a window that ends at a reset time:
// five_hour, seven_day, one of a model or group, or one named by its
// length.
func timedWindow(id string) bool {
	if _, ok := wire.UsageWindowLength(id); ok {
		return true
	}
	return wire.UsageWindowScoped(id)
}

// ---------------------------------------------------------------------------
// Codex

// Codex reads a Codex rollout as it grows; it keeps the windows of the
// newest token_count between reads.
type Codex struct {
	limits []usage.Window
}

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type       string          `json:"type"`
		RateLimits json.RawMessage `json:"rate_limits"`
		Error      *struct {
			Info json.RawMessage `json:"codex_error_info"`
		} `json:"error"`
	} `json:"payload"`
}

var (
	codexTokenCount = []byte(`"token_count"`)
	codexLimitError = []byte(`usage_limit_exceeded`)
)

// Feed reads the complete lines appended to the rollout (b) and reports
// the last turn among them that ended refused by a usage limit. The
// windows are those at 100% or more of the token_count before it (none
// when it told none: the account's windows say). A token_count of a
// workspace's credits or spend limit (rate_limit_reached_type
// workspace_*) makes the refusal no limit stop; one of a limit other than
// codex's own (limit_id) is left out.
func (c *Codex) Feed(b []byte) (Stop, bool) {
	var out Stop
	var hit bool
	var workspace bool
	for line := range bytes.Lines(b) {
		switch {
		case bytes.Contains(line, codexTokenCount):
			var l codexLine
			if json.Unmarshal(line, &l) != nil || l.Payload.Type != "token_count" {
				continue
			}
			var rl struct {
				LimitID string `json:"limit_id"`
				Reached string `json:"rate_limit_reached_type"`
			}
			if json.Unmarshal(l.Payload.RateLimits, &rl) != nil || rl.LimitID != "" && rl.LimitID != "codex" {
				continue
			}
			at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
			read, _ := usage.CodexRateLimits(l.Payload.RateLimits, at)
			c.limits = c.limits[:0]
			for _, w := range read.Windows {
				if w.UsedPercent >= 100 {
					c.limits = append(c.limits, w)
				}
			}
			workspace = strings.HasPrefix(rl.Reached, "workspace_")
		case bytes.Contains(line, codexLimitError):
			var l codexLine
			if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" ||
				l.Payload.Type != "task_complete" && l.Payload.Type != "turn_complete" ||
				l.Payload.Error == nil || !codexUsageLimit(l.Payload.Error.Info) || workspace {
				continue
			}
			out, hit = Stop{}, true
			if len(c.limits) > 0 {
				out.Windows = append([]usage.Window(nil), c.limits...)
			}
		}
	}
	return out, hit
}

// codexUsageLimit reports whether a codex_error_info is
// usage_limit_exceeded: the bare variant, or one carrying data.
func codexUsageLimit(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "usage_limit_exceeded"
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	_, ok := m["usage_limit_exceeded"]
	return ok
}

// ---------------------------------------------------------------------------
// omp

// ompUsageLimit is the UsageLimit bit of omp's errorId (packages/ai
// error/flags.ts).
const ompUsageLimit = 524288

type ompLine struct {
	Type    string `json:"type"`
	Message struct {
		Role       string `json:"role"`
		Provider   string `json:"provider"`
		StopReason string `json:"stopReason"`
		ErrorID    int64  `json:"errorId"`
	} `json:"message"`
}

// Omp reads the end of an omp session file: its last message is an
// assistant reply that stopped on an error with the UsageLimit bit.
func Omp(tail []byte) (Stop, bool) {
	var out Stop
	var hit bool
	eachLineBack(tail, func(line []byte) bool {
		var l ompLine
		if json.Unmarshal(line, &l) != nil || l.Type != "message" || l.Message.Role == "" {
			return true
		}
		m := l.Message
		if m.Role == "assistant" && m.StopReason == "error" && m.ErrorID&ompUsageLimit != 0 {
			out, hit = Stop{Provider: m.Provider}, true
		}
		return false
	})
	return out, hit
}

// ---------------------------------------------------------------------------
// Antigravity CLI

type agyLine struct {
	Type    string `json:"type"`
	Model   string `json:"model"`
	Error   string `json:"error"`
	Content string `json:"content"`
}

// agyQuota is how Antigravity CLI's own code tells a quota error by its
// text, less its rate limits (a passing server limit).
var agyQuota = regexp.MustCompile(`(?i)RESOURCE_EXHAUSTED|quota|exhausted your capacity`)

// Antigravity reads the end of an Antigravity CLI transcript: its last
// step (Antigravity CLI's own notes aside) is an ERROR_MESSAGE about the
// quota. Model is the model of the last reply before it, if the tail has
// one.
func Antigravity(tail []byte) (Stop, bool) {
	var out Stop
	var hit bool
	eachLineBack(tail, func(line []byte) bool {
		var l agyLine
		if json.Unmarshal(line, &l) != nil || l.Type == "" || l.Type == "SYSTEM_MESSAGE" {
			return true
		}
		if !hit {
			if l.Type != "ERROR_MESSAGE" || !agyQuota.MatchString(l.Error+"\n"+l.Content) {
				return false
			}
			hit = true
			return true
		}
		if l.Type == "PLANNER_RESPONSE" && l.Model != "" {
			out.Model = l.Model
			return false
		}
		return true
	})
	return out, hit
}
