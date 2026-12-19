package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/obutora/stagent/internal/wire"
)

// loginKey is independent of the host, directory and rotating credentials.
// Prefer the provider's opaque identifier. Never identify a redacted report.
func loginKey(h, id, email string) string {
	identity := strings.TrimSpace(id)
	if identity == "" {
		identity = strings.ToLower(strings.TrimSpace(email))
		if !strings.Contains(identity, "@") {
			return ""
		}
	}
	if strings.Contains(identity, "*") {
		return ""
	}
	sum := sha256.Sum256([]byte(h + "\x00" + identity))
	return hex.EncodeToString(sum[:])
}

// present checks for a nonempty JSON string without retaining the secret.
type present bool

func (p *present) UnmarshalJSON(b []byte) error {
	*p = len(b) > 2 && b[0] == '"'
	return nil
}

// LoginKey reads only local login metadata. A profile or a directory full
// of past sessions alone does not imply that the account is signed in.
func (a Account) LoginKey(home string, macKeychain bool) string {
	switch a.Harness {
	case wire.HarnessCodex:
		var auth struct {
			Tokens struct {
				AccountID string  `json:"account_id"`
				Access    present `json:"access_token"`
			} `json:"tokens"`
		}
		b, err := os.ReadFile(filepath.Join(a.Dir, "auth.json"))
		if err != nil || json.Unmarshal(b, &auth) != nil || !auth.Tokens.Access {
			return ""
		}
		return loginKey(a.Harness, auth.Tokens.AccountID, "")
	case wire.HarnessClaude:
		profile := filepath.Join(a.Dir, ".claude.json")
		if a.ConfigEnv == "" && a.Dir == filepath.Join(home, ".claude") {
			profile = filepath.Join(home, ".claude.json")
		}
		var cfg struct {
			Account struct {
				ID    string `json:"accountUuid"`
				Email string `json:"emailAddress"`
			} `json:"oauthAccount"`
		}
		b, err := os.ReadFile(profile)
		if err != nil || json.Unmarshal(b, &cfg) != nil {
			return ""
		}
		key := loginKey(a.Harness, cfg.Account.ID, cfg.Account.Email)
		if key == "" {
			return ""
		}
		var creds struct {
			OAuth struct {
				Access present `json:"accessToken"`
			} `json:"claudeAiOauth"`
		}
		b, err = os.ReadFile(filepath.Join(a.Dir, ".credentials.json"))
		if err == nil && json.Unmarshal(b, &creds) == nil && creds.OAuth.Access {
			return key
		}
		if macKeychain {
			// Without -w this only checks for the item, not its password.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", KeychainService(a.ConfigEnv)).Run() == nil {
				return key
			}
		}
	}
	return ""
}

// LoginKey asks agy for its current OAuth login, never its token. The
// status command runs alongside /usage, not on the usage.get RPC path.
func (a AgyUsage) LoginKey(ctx context.Context) string {
	run := a.Run
	if run == nil {
		run = runAgy
	}
	b, err := run(ctx, a.Bin, "login", "--status")
	if err != nil {
		return ""
	}
	name, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "Signed in as ")
	if !ok {
		return ""
	}
	email, ok := strings.CutSuffix(name, " (Google OAuth).")
	if !ok {
		return ""
	}
	return loginKey(wire.HarnessAntigravity, "", email)
}

// SetAgyLogin records the most recent login check, including logout.
func (l *Limits) SetAgyLogin(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	changed := key != l.agyLogin
	l.agyLogin = key
	return changed
}

// AgyLogin is the digest of the last confirmed agy login.
func (l *Limits) AgyLogin() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.agyLogin
}

// SetOmpLogins replaces the live accounts for only the providers polled.
// History is never evidence of a login. Keep these reports separate from
// the per-directory cache: two logins may have very different quotas.
func (l *Limits) SetOmpLogins(harnesses []string, ms []OmpMeasurement) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ompLogins == nil {
		l.ompLogins = make(map[string][]OmpMeasurement)
	}
	changed := false
	for _, h := range harnesses {
		if l.ompErrors[h] != nil {
			delete(l.ompErrors, h)
			changed = true
		}
		var live []OmpMeasurement
		for _, m := range ms {
			if m.Harness == h && m.AccountKey != "" {
				live = append(live, m)
			}
		}
		if !slices.EqualFunc(l.ompLogins[h], live, func(a, b OmpMeasurement) bool {
			return a.AccountKey == b.AccountKey && slices.Equal(a.Windows, b.Windows)
		}) {
			changed = true
		}
		l.ompLogins[h] = live
	}
	return changed
}

// WithOmpLogins separates the live omp logins from the directory's native
// login in the app's report. Merge only when the provider IDs agree. An
// unidentified historical value stays visible to older apps without a key.
func (l *Limits) WithOmpLogins(accounts []wire.UsageLimits, now time.Time) []wire.UsageLimits {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(accounts) - 1; i >= 0; i-- {
		a := accounts[i]
		n := l.native[a.Harness]
		if n == nil || n.ConfigDir != a.ConfigDir {
			// A restored cache may contain only historical omp windows.
			if a.AccountKey != "" && slices.ContainsFunc(a.Windows, isOmpWindow) {
				if slices.ContainsFunc(a.Windows, func(w wire.UsageLimitWindow) bool { return !isOmpWindow(w) }) {
					accounts[i].Windows = slices.DeleteFunc(a.Windows, isOmpWindow)
				} else {
					accounts[i].AccountKey = ""
				}
			}
			continue
		}
		live := l.ompLogins[a.Harness]
		if len(live) == 0 && (a.AccountKey == "" || len(n.Windows) == 0) {
			accounts[i].AccountKey = ""
			continue
		}
		if n.AccountKey != a.AccountKey {
			a.AccountKey = ""
		}
		a.Windows = append(a.Windows[:0], n.Windows...)
		merge := func(row *wire.UsageLimits, m OmpMeasurement) {
			recordWindows(row, m.Measurement)
			for j := range row.Windows {
				if isOmpWindow(row.Windows[j]) {
					row.Windows[j].Error = l.ompErrors[a.Harness]
				}
			}
		}
		for _, m := range live {
			if m.AccountKey == a.AccountKey || len(a.Windows) == 0 {
				if m.AccountKey != a.AccountKey {
					a.AccountKey, a.Plan = m.AccountKey, ""
				}
				merge(&a, m)
				continue
			}
			row := wire.UsageLimits{Harness: a.Harness, ConfigDir: a.ConfigDir, AccountKey: m.AccountKey}
			merge(&row, m)
			orderWindows(row.Windows, now)
			accounts = slices.Insert(accounts, i+1, row)
		}
		orderWindows(a.Windows, now)
		accounts[i] = a
	}
	return accounts
}

func isOmpWindow(w wire.UsageLimitWindow) bool {
	return w.Source == wire.UsageSourceOmpUsage
}
