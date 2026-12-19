package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/usage"
	"github.com/obutora/stagent/internal/wire"
)

func TestUsageGetLoginKeys(t *testing.T) {
	e := startPrivateAPI(t, fastConfig())
	c, _ := e.client()
	profile := `{"oauthAccount":{"accountUuid":"private-uuid","emailAddress":"alice@example.org"}}`
	e.write(filepath.Join(e.layout.Home, ".claude.json"), profile)
	other := filepath.Join(e.layout.Home, "another")
	e.write(filepath.Join(other, ".claude.json"), profile)
	e.write(filepath.Join(other, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"different-token"}}`)
	for _, a := range []struct{ h, dir string }{{wire.HarnessClaude, e.claudeDir}, {wire.HarnessClaude, other}, {wire.HarnessCodex, e.codexDir}} {
		e.d.recordLimits(a.h, a.dir, usage.Measurement{Source: wire.UsageSourcePrivateAPI, At: e.clk.now(), Windows: []usage.Window{{ID: wire.UsageWindowFiveHour, UsedPercent: 5, ResetsAt: e.clk.now().Add(time.Hour).UnixMilli()}}})
	}
	keys := func() map[string]string {
		t.Helper()
		var r wire.UsageGetResult
		call(t, c, wire.MethodUsageGet, wire.UsageGetParams{}, &r)
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"private-uuid", "alice@example.org", "acct-1", "different-token", "SECRET-"} {
			if strings.Contains(string(b), secret) || strings.Contains(e.logs.text(), secret) {
				t.Fatal("login details leaked")
			}
		}
		out := map[string]string{}
		for _, a := range r.Limits {
			out[a.ConfigDir] = a.AccountKey
		}
		return out
	}
	before := keys()
	if before[other] == "" || before[other] != before[e.claudeDir] || before[e.codexDir] == "" || before[e.codexDir] == before[other] {
		t.Fatalf("keys across configuration directories: %v", before)
	}
	e.write(filepath.Join(e.codexDir, "auth.json"), `{"tokens":{"account_id":"new","access_token":"other"}}`)
	if keys()[e.codexDir] != "" {
		t.Fatal("previous login's measurements attributed to the new login")
	}
	e.d.recordLimits(wire.HarnessCodex, e.codexDir, usage.Measurement{Source: wire.UsageSourcePrivateAPI, At: e.clk.now(), Windows: []usage.Window{{ID: wire.UsageWindowFiveHour, UsedPercent: 1, ResetsAt: e.clk.now().Add(time.Hour).UnixMilli()}}})
	if key := keys()[e.codexDir]; key == "" || key == before[e.codexDir] {
		t.Fatal("new login's lower measurement was not accepted")
	}
	// A profile, historical windows and an API key are not subscription logins.
	if err := os.Remove(filepath.Join(other, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	e.write(filepath.Join(e.codexDir, "auth.json"), `{"OPENAI_API_KEY":"SECRET-api"}`)
	after := keys()
	if len(after) != 3 || after[other] != "" || after[e.codexDir] != "" || after[e.claudeDir] != before[e.claudeDir] {
		t.Fatalf("keys after logout: %v", after)
	}
}

func TestUsageGetOmpLogins(t *testing.T) {
	e := startPrivateAPI(t, fastConfig())
	c, _ := e.client()
	s := &ompState{live: map[string]*usage.APISchedule{wire.HarnessClaude: {}, wire.HarnessCodex: {}}}
	out := `{"reports":[
		{"provider":"anthropic","metadata":{"accountId":"first"},"fetchedAt":1000,"limits":[{"scope":{"windowId":"5h"},"window":{"resetsAt":1900000000000},"amount":{"unit":"percent","usedFraction":0.1}}]},
		{"provider":"anthropic","metadata":{"accountId":"second"},"fetchedAt":2000,"limits":[{"scope":{"windowId":"5h"},"window":{"resetsAt":1900000000000},"amount":{"unit":"percent","usedFraction":0.2}}]},
		{"provider":"openai-codex","metadata":{"accountId":"acct-1"},"fetchedAt":3000,"limits":[{"scope":{"windowId":"5h"},"window":{"resetsAt":1900000000000},"amount":{"unit":"percent","usedFraction":0.3}}]}]}`
	o := usage.OmpUsage{Run: func(context.Context, string, ...string) ([]byte, error) { return []byte(out), nil }}
	get := func() map[string]float64 {
		var r wire.UsageGetResult
		call(t, c, wire.MethodUsageGet, wire.UsageGetParams{}, &r)
		seen := map[string]float64{}
		for _, a := range r.Limits {
			if a.AccountKey != "" {
				seen[a.AccountKey] = pct(a.Windows[0])
			}
		}
		return seen
	}
	// The two Claude logins have different quotas. A native Codex login
	// matches the one held by omp, even though its directory is unrelated.
	e.d.recordLimits(wire.HarnessCodex, e.codexDir, usage.Measurement{
		Source: wire.UsageSourceCodexRollout, At: e.clk.now(),
		Windows: []usage.Window{{ID: wire.UsageWindowFiveHour, UsedPercent: 40, ResetsAt: 1900000000000}},
	})
	e.d.liveOmp(context.Background(), s, o, e.clk.now(), "", privateAPIHarnesses[:])
	before := get()
	shares := map[float64]bool{}
	for _, pct := range before {
		shares[pct] = true
	}
	if len(before) != 3 || !shares[10] || !shares[20] || !shares[40] {
		t.Fatalf("live accounts and native measurements: %v", before)
	}
	out = `invalid`
	e.d.liveOmp(context.Background(), s, o, e.clk.now(), "", privateAPIHarnesses[:])
	var failed wire.UsageGetResult
	call(t, c, wire.MethodUsageGet, wire.UsageGetParams{}, &failed)
	if len(get()) != 3 {
		t.Fatal("transient failure discarded confirmed logins")
	}
	for _, a := range failed.Limits {
		if a.AccountKey != "" && (a.Windows[0].Error != nil) != (a.Harness == wire.HarnessClaude) {
			t.Fatalf("wrong error attribution: %+v", a)
		}
	}
	out = `{"reports":[]}`
	e.d.liveOmp(context.Background(), s, o, e.clk.now(), wire.HarnessClaude, []string{wire.HarnessClaude})
	after := get()
	if len(after) != 1 {
		t.Fatalf("Claude logout changed other providers: %v", after)
	}
	for k, used := range after {
		if used != 40 || before[k] != 40 {
			t.Fatalf("wrong remaining account: %v", after)
		}
	}
}
