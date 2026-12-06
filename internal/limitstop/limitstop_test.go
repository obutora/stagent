package limitstop

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/obutora/stagent/internal/usage"
)

func lines(ls ...string) []byte { return []byte(strings.Join(ls, "\n") + "\n") }

// Claude Code writes one synthetic assistant line for a turn the account's
// own limit refused (apiError usage_limit_reached), naming the window and
// its reset (unix seconds). A server-side rate limit (no apiError) and an
// overage or spend limit are no limit stop, nor is a turn that went on.
func TestClaude(t *testing.T) {
	const user = `{"type":"user","message":{"role":"user","content":"go on"}}`
	const reply = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`
	limit := func(kind string) string {
		return `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","apiErrorStatus":429,"apiError":"usage_limit_reached",` +
			`"apiErrorParams":{"rate_limit_info":{"status":"rejected","rateLimitType":"` + kind + `","resetsAt":1796470000}},` +
			`"message":{"role":"assistant","content":[{"type":"text","text":"You've hit your session limit · resets 3:45pm"}]}}`
	}
	for _, tc := range []struct {
		name string
		tail []byte
		want *Stop
	}{
		{"five hours", lines(user, limit("five_hour"), `{"type":"system","subtype":"turn_duration"}`),
			&Stop{Windows: []usage.Window{{ID: "five_hour", ResetsAt: 1796470000000}}}},
		{"weekly of a model", lines(user, limit("seven_day_opus")),
			&Stop{Windows: []usage.Window{{ID: "seven_day_opus", ResetsAt: 1796470000000}}}},
		{"server limit", lines(user, `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","message":{"role":"assistant","content":"Server is temporarily limiting requests"}}`), nil},
		{"overage", lines(user, limit("overage")), nil},
		{"turn went on", lines(limit("five_hour"), user, reply), nil},
		{"params under message", lines(user, `{"type":"assistant","isApiErrorMessage":true,"message":{"role":"assistant","apiError":"usage_limit_reached","apiErrorParams":{"rate_limit_info":{"rateLimitType":"seven_day","resetsAt":1796470000}}}}`),
			&Stop{Windows: []usage.Window{{ID: "seven_day", ResetsAt: 1796470000000}}}},
		{"no reset", lines(user, `{"type":"assistant","isApiErrorMessage":true,"apiError":"usage_limit_reached","apiErrorParams":{"rate_limit_info":{"rateLimitType":"five_hour"}}}`), nil},
		{"cut first line", []byte(`ngth":3}` + "\n" + limit("five_hour") + "\n"), &Stop{Windows: []usage.Window{{ID: "five_hour", ResetsAt: 1796470000000}}}},
	} {
		got, ok := Claude(tc.tail)
		check(t, tc.name, got, ok, tc.want)
	}
}

func check(t *testing.T, name string, got Stop, ok bool, want *Stop) {
	t.Helper()
	switch {
	case want == nil && ok:
		t.Errorf("%s: limit stop %+v, want none", name, got)
	case want != nil && !ok:
		t.Errorf("%s: no limit stop, want %+v", name, *want)
	case want != nil && !reflect.DeepEqual(got, *want):
		t.Errorf("%s: %+v, want %+v", name, got, *want)
	}
}

// Codex ends a refused turn with task_complete (turn_complete) carrying
// codex_error_info usage_limit_exceeded; the windows that ran out are the
// ones at 100% in the token_count before it, also when that came in an
// earlier read. A workspace's credits or spend limit, another limit_id's
// windows and other errors are no limit stop.
func TestCodex(t *testing.T) {
	const ts = `"timestamp":"2026-12-06T01:00:00.000Z"`
	tokens := func(rl string) string {
		return `{` + ts + `,"type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":` + rl + `}}`
	}
	full := tokens(`{"limit_id":"codex","primary":{"used_percent":100.0,"window_minutes":300,"resets_at":1796470000},"secondary":{"used_percent":40.0,"window_minutes":10080,"resets_at":1796900000},"plan_type":"plus","rate_limit_reached_type":"rate_limit_reached"}`)
	both := tokens(`{"primary":{"used_percent":100.0,"window_minutes":300,"resets_at":1796470000},"secondary":{"used_percent":100.0,"window_minutes":10080,"resets_at":1796900000}}`)
	done := func(info string) string {
		return `{` + ts + `,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":null,"error":{"message":"You've hit your usage limit.","codex_error_info":` + info + `}}}`
	}
	turn := `{` + ts + `,"type":"event_msg","payload":{"type":"turn_complete","turn_id":"t1","error":{"message":"limit","codex_error_info":"usage_limit_exceeded"}}}`
	five := usage.Window{ID: "five_hour", UsedPercent: 100, ResetsAt: 1796470000000}
	week := usage.Window{ID: "seven_day", UsedPercent: 100, ResetsAt: 1796900000000}

	for _, tc := range []struct {
		name  string
		reads [][]byte
		want  *Stop
	}{
		{"five hours", [][]byte{lines(full, done(`"usage_limit_exceeded"`))}, &Stop{Windows: []usage.Window{five}}},
		{"both windows", [][]byte{lines(both, turn)}, &Stop{Windows: []usage.Window{five, week}}},
		{"windows in an earlier read", [][]byte{lines(full), lines(done(`"usage_limit_exceeded"`))}, &Stop{Windows: []usage.Window{five}}},
		{"no windows told", [][]byte{lines(done(`"usage_limit_exceeded"`))}, &Stop{}},
		{"workspace credits", [][]byte{lines(tokens(`{"primary":{"used_percent":100.0,"window_minutes":300,"resets_at":1796470000},"rate_limit_reached_type":"workspace_owner_credits_depleted"}`), done(`"usage_limit_exceeded"`))}, nil},
		{"model limit", [][]byte{lines(tokens(`{"limit_id":"gpt-6-codex","primary":{"used_percent":100.0,"window_minutes":300,"resets_at":1796470000}}`), done(`"usage_limit_exceeded"`))}, &Stop{}},
		{"other error", [][]byte{lines(full, done(`{"http_connection_failed":{"http_status_code":502}}`))}, nil},
		{"spend limit", [][]byte{lines(full, done(`"organization_spend_limit_exceeded"`))}, nil},
		{"error with data", [][]byte{lines(full, done(`{"usage_limit_exceeded":{}}`))}, &Stop{Windows: []usage.Window{five}}},
		{"turn ended well", [][]byte{lines(full, `{`+ts+`,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"ok"}}`)}, nil},
	} {
		var c Codex
		var got Stop
		var ok bool
		for _, r := range tc.reads {
			if s, hit := c.Feed(r); hit {
				got, ok = s, true
			}
		}
		check(t, tc.name, got, ok, tc.want)
	}
}

// omp writes the refused reply with stopReason error and the UsageLimit
// bit (524288) in errorId; the provider names whose windows ran out.
func TestOmp(t *testing.T) {
	msg := func(stop string, id int, provider string) string {
		return `{"type":"message","id":"m","message":{"role":"assistant","provider":"` + provider + `","model":"claude-opus-5-5","stopReason":"` + stop +
			`","errorId":` + strconv.Itoa(id) + `,"errorMessage":"You have hit your usage limit"}}`
	}
	const user = `{"type":"message","message":{"role":"user","content":"go"}}`
	for _, tc := range []struct {
		name string
		tail []byte
		want *Stop
	}{
		{"usage limit", lines(user, msg("error", 524288|1, "anthropic")), &Stop{Provider: "anthropic"}},
		{"codex", lines(user, msg("error", 524288, "openai-codex"), `{"type":"model_change"}`), &Stop{Provider: "openai-codex"}},
		{"other error", lines(user, msg("error", 1, "anthropic")), nil},
		{"aborted", lines(user, msg("aborted", 134221824, "anthropic")), nil},
		{"turn went on", lines(msg("error", 524288, "anthropic"), user), nil},
	} {
		got, ok := Omp(tc.tail)
		check(t, tc.name, got, ok, tc.want)
	}
}

// Antigravity CLI ends a turn the quota refused with an ERROR_MESSAGE step
// saying so; the model of the reply before it names the quota group.
func TestAntigravity(t *testing.T) {
	const planner = `{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","created_at":"2026-12-06T01:00:00Z"}`
	const user = `{"step_index":4,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>go</USER_REQUEST>"}`
	quota := `{"step_index":5,"type":"ERROR_MESSAGE","status":"ERROR","error":"You have exhausted your quota on this model."}`
	for _, tc := range []struct {
		name string
		tail []byte
		want *Stop
	}{
		{"quota", lines(planner, user, quota), &Stop{Model: "gemini-4-neon-high"}},
		{"in content", lines(planner, `{"step_index":5,"type":"ERROR_MESSAGE","content":"RESOURCE_EXHAUSTED: quota"}`), &Stop{Model: "gemini-4-neon-high"}},
		{"no model", lines(user, quota), &Stop{}},
		{"other error", lines(planner, `{"step_index":5,"type":"ERROR_MESSAGE","error":"internal error"}`), nil},
		{"turn went on", lines(quota, planner), nil},
	} {
		got, ok := Antigravity(tc.tail)
		check(t, tc.name, got, ok, tc.want)
	}
}
