package usage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

func TestLoginSwitchAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limits.json")
	now := time.Unix(1800000000, 0)
	m := Measurement{Owner: "first", Source: wire.UsageSourceCodexRollout, At: now, Windows: []Window{{ID: wire.UsageWindowFiveHour, UsedPercent: 95, ResetsAt: now.Add(time.Hour).UnixMilli()}}}
	l := OpenLimits(path)
	if _, err := l.Record("codex", "dir", m); err != nil {
		t.Fatal(err)
	}
	l = OpenLimits(path)
	m.Owner = "second"
	if _, err := l.Record("codex", "dir", m); err != nil {
		t.Fatal(err)
	}
	if l.ReportForApp(now)[0].AccountKey != "first" {
		t.Fatal("replayed rollout changed owner")
	}
	m.At = now.Add(time.Minute)
	m.Windows[0].UsedPercent = 1
	if _, err := l.Record("codex", "dir", m); err != nil {
		t.Fatal(err)
	}
	row := l.ReportForApp(now)[0]
	if row.AccountKey != "second" || *row.Windows[0].UsedPercent != 1 || l.Report(now)[0].AccountKey != "" {
		t.Fatal("wrong quota after login switch")
	}
}

func TestOmpQuotaNeverRelabelledAfterLogout(t *testing.T) {
	h := wire.HarnessCodex
	now := time.Unix(1800000000, 0)
	dir := t.TempDir()
	path := filepath.Join(dir, "limits.json")
	l := OpenLimits(path)
	m := Measurement{Owner: "native", Source: wire.UsageSourceCodexRollout, At: now, Windows: []Window{{ID: wire.UsageWindowSevenDay, UsedPercent: 8, ResetsAt: now.Add(time.Hour).UnixMilli()}}}
	if _, err := l.Record(h, dir, m); err != nil {
		t.Fatal(err)
	}
	m.Source = wire.UsageSourceOmpUsage
	m.Windows[0].UsedPercent = 96
	l.SetOmpLogins([]string{h}, []OmpMeasurement{{Harness: h, AccountKey: "omp-only", Measurement: m}})
	if _, err := l.Record(h, dir, m); err != nil {
		t.Fatal(err)
	}
	rows := func() []wire.UsageLimits {
		r := l.Report(now)
		r[0].AccountKey = "native"
		return l.WithOmpLogins(r, now)
	}
	if r := rows(); len(r) != 2 || r[0].AccountKey != "native" || *r[0].Windows[0].UsedPercent != 8 || r[1].AccountKey != "omp-only" || *r[1].Windows[0].UsedPercent != 96 {
		t.Fatalf("two different logins: %+v", r)
	}
	l.SetOmpLogins([]string{h}, nil)
	if r := rows(); len(r) != 1 || r[0].AccountKey != "native" || *r[0].Windows[0].UsedPercent != 8 {
		t.Fatalf("omp window attributed to native login: %+v", r)
	}
	// The directory-based cache holds omp's value. A daemon restart
	// does not turn it into evidence of either login.
	l = OpenLimits(path)
	if r := rows(); len(r) != 1 || r[0].AccountKey != "" || *r[0].Windows[0].UsedPercent != 96 {
		t.Fatalf("restored historical report: %+v", r)
	}
}
