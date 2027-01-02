package notify

import (
	"net/url"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// The notifications of a schedule's runs (reason "schedule") replace one
// another per schedule, not per session: ntfy's sequence ID and the chat
// message a newer one replaces are keyed by ReplaceKey. Their links carry
// sc=<schedule id> and r=<run id> instead of s=. Those of a limit window
// replace one another per window and reset time (usage.go). A host
// question's push (reason ask) is keyed by the question and links ask=<id>.

// scheduleKeyPrefix starts the ReplaceKey of a schedule's notifications,
// delegationKeyPrefix a delegation request's, askKeyPrefix a host
// question's; a session id (16 hex characters) never does.
const (
	scheduleKeyPrefix   = "schedule_"
	delegationKeyPrefix = "delegation_"
	askKeyPrefix        = "ask_"
	// suggestionKey is the ReplaceKey of every notification about
	// suggestions: the newest stands for them all.
	suggestionKey = "suggestion"
)

// ReplaceKey is what n replaces and is replaced by: its schedule's for a
// notification of a schedule's run, its window's for a limit window's
// (usageReplaceKey, or what stands for it), its request's for a delegation
// request's, its question's for a host question's (AskKey), else its
// session ("": none).
func ReplaceKey(n wire.NotificationData) string {
	switch {
	case n.ReplaceKey != "":
		return n.ReplaceKey
	case n.AskID != "":
		return AskKey(n.AskID)
	case n.ScheduleID != "":
		return scheduleKeyPrefix + n.ScheduleID
	case n.DelegationID != "":
		return delegationKeyPrefix + n.DelegationID
	case n.Reason == wire.ReasonSuggestion:
		return suggestionKey
	case isUsage(n):
		return usageReplaceKey(n)
	}
	return n.SessionID
}

// AskKey is the ReplaceKey of host question id's push, which Sender.Clear
// takes to dismiss it once the question closed.
func AskKey(id string) string { return askKeyPrefix + id }

// IsAskKey reports whether key (a ReplaceKey, or a session of
// ChatSessions) is a host question's.
func IsAskKey(key string) bool { return strings.HasPrefix(key, askKeyPrefix) }

// IsSessionKey reports whether key (a ReplaceKey, or a session of
// ChatSessions) is a session's: a schedule's, a limit window's or a
// delegation request's is settled by no session, and a host question's
// settles with its question.
func IsSessionKey(key string) bool {
	return !strings.HasPrefix(key, scheduleKeyPrefix) && !strings.HasPrefix(key, usageKeyPrefix) &&
		!strings.HasPrefix(key, delegationKeyPrefix) && key != suggestionKey && !IsAskKey(key)
}

// linkValues are the values a link to n carries besides h: s=<session>,
// or sc=<schedule> and r=<run> (when known), or an empty sc= for a digest
// folding some schedule's notification (the host's schedules), or
// u=<harness> for a limit window's (an empty u= for a digest folding one
// or at notify.content minimal: the host's usage screen either way), or dl=<request> for a delegation
// request's, or sg=1 for the suggestions, or ask=<id> for a host question's.
func linkValues(n wire.NotificationData) url.Values {
	v := url.Values{}
	switch {
	case n.AskID != "":
		v.Set("ask", n.AskID)
	case n.ScheduleID != "":
		v.Set("sc", n.ScheduleID)
		if n.RunID != "" {
			v.Set("r", n.RunID)
		}
	case isUsage(n):
		v.Set("u", n.Harness)
	case n.DelegationID != "":
		v.Set("dl", n.DelegationID)
	case n.Reason == wire.ReasonSuggestion:
		v.Set("sg", "1")
	case n.Schedules:
		v.Set("sc", "")
	case n.Usage:
		v.Set("u", "")
	case n.SessionID != "":
		v.Set("s", n.SessionID)
	}
	return v
}

// ClickURLOf is the link an ntfy push of n opens (ClickURL), with sc= and
// r= for a schedule's run, u= for a limit window.
func ClickURLOf(clickBase, hostID string, n wire.NotificationData) string {
	if !sessionless(n) {
		return ClickURL(clickBase, hostID, n.SessionID)
	}
	base := ClickURL(clickBase, hostID, "")
	if base == "" {
		return ""
	}
	u, _ := url.Parse(base)
	q := u.Query()
	for k, vs := range linkValues(n) {
		q[k] = vs
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// PageURLOf is the link to the open page for a push of n (PageURL), with
// sc= and r= for a schedule's run, u= for a limit window.
func PageURLOf(clickPage, hostID string, n wire.NotificationData) string {
	if !sessionless(n) {
		return PageURL(clickPage, hostID, n.SessionID)
	}
	base := PageURL(clickPage, hostID, "")
	if base == "" {
		return ""
	}
	return base + "&" + linkValues(n).Encode()
}

// sessionless reports whether n links elsewhere than to its session: a
// schedule's, a limit window's, a delegation request's or a host
// question's notification, or a digest folding one of the first two, or
// one about suggestions.
func sessionless(n wire.NotificationData) bool {
	return n.ScheduleID != "" || n.Schedules || isUsage(n) || n.Usage || n.DelegationID != "" || n.Reason == wire.ReasonSuggestion || n.AskID != ""
}
