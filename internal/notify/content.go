package notify

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"

	"github.com/obutora/stagent/internal/wire"
)

// What of a notification leaves the host (notify.content). compose is the
// only way from the notifications to a push: every channel, the kept chat
// messages and notify.test take what it returns, so nothing a level leaves
// out reaches any of them. Both reduced levels build their text from the
// reason and drop the rest, so a new reason or field says nothing until it
// is given its place here.

// minimalTitle is the title of every push at ContentMinimal.
const minimalTitle = "SSH Term"

// compose is the one push of ns, folded, titled with the host and reduced
// to cfg.Content.
func compose(cfg wire.NotifyConfig, ns []wire.NotificationData, hostname func() (string, error)) wire.NotificationData {
	content := contentOf(cfg.Content)
	if content != wire.ContentFull {
		reduced := make([]wire.NotificationData, len(ns))
		for i, n := range ns {
			n.Title, n.Body = projectTitle(n), projectBody(cfg.Lang, n)
			n.TaskLabel, n.ProjectTitle = "", ""
			reduced[i] = n
		}
		ns = reduced
	}
	n := Fold(ns, cfg.Lang)
	if content == wire.ContentMinimal {
		return minimal(cfg.Lang, n)
	}
	project := n
	project.Title, project.TaskLabel = projectTitle(n), ""
	n = labelled(n, cfg.HostLabel, hostname)
	if content == wire.ContentFull {
		// For a kept chat message, should notify.content be lowered.
		n.ProjectTitle = labelled(project, cfg.HostLabel, hostname).Title
	}
	return n
}

// projectTitle is n's title at ContentProject: the one the daemon gave for
// it, or n's own for the reasons whose title is made of phrases and service
// names alone. Any other is not trusted to hold only project names.
func projectTitle(n wire.NotificationData) string {
	switch n.Reason {
	case "test", "digest", wire.ReasonUsageLimit, wire.ReasonSuggestion, wire.ReasonDelegation, wire.ReasonAsk:
		return n.Title
	}
	return cmp.Or(n.ProjectTitle, minimalTitle)
}

// contentOf is the level v names: full when unset, minimal for a value
// this stagent does not know (a hand-edited config.json).
func contentOf(v string) string {
	switch v {
	case "":
		return wire.ContentFull
	case wire.ContentProject, wire.ContentFull:
		return v
	}
	return wire.ContentMinimal
}

// projectBody is n's body at ContentProject: a fixed phrase. The reasons
// whose body the daemon writes from phrases alone keep it.
func projectBody(lang string, n wire.NotificationData) string {
	switch n.Reason {
	case "exited", "schedule", "test", "digest", wire.ReasonUsageLimit, wire.ReasonResume, wire.ReasonSuggestion, wire.ReasonDelegation, wire.ReasonAsk:
		return n.Body
	}
	return minimalBody(lang, n)
}

// minimalBody is n's body at ContentMinimal: what kind of notification it
// is, naming nothing. A digest's is its title, which only counts.
func minimalBody(lang string, n wire.NotificationData) string {
	p := PhraseAttention
	switch n.Reason {
	case "digest":
		return n.Title
	case "needs_approval":
		p = PhraseNeedsApproval
	case "waiting_input":
		p = PhraseWaitingInput
	case "turn_complete":
		p = PhraseTurnComplete
		if n.Level == wire.LevelWarn {
			p = PhraseProgramError
		}
	case "exited":
		p = PhraseExited
	case "terminal":
		p = PhraseTerminal
	case "test":
		p = PhraseTest
	case "schedule":
		p = PhraseScheduleNews
	case wire.ReasonUsageLimit:
		p = PhraseLimitNews
	case wire.ReasonResume:
		p = PhraseResumeNot
	case wire.ReasonSuggestion:
		p = PhraseSuggestions
	case wire.ReasonDelegation:
		p = PhraseDelegationRequest
	case wire.ReasonAsk:
		p = PhraseAsk
	}
	return Text(lang, p)
}

// minimal is n (folded, not labelled) at ContentMinimal. Only the kind,
// the count and the ids its link and its replacing need stay. A limit
// window's harness and window go: it links to the host's usage screen as a
// digest does, and a hash stands for the window.
func minimal(lang string, n wire.NotificationData) wire.NotificationData {
	m := wire.NotificationData{
		Title: minimalTitle, Body: minimalBody(lang, n),
		Level: n.Level, Reason: n.Reason, Count: n.Count, Question: n.Question,
		SessionID: n.SessionID, ScheduleID: n.ScheduleID, RunID: n.RunID, DelegationID: n.DelegationID, AskID: n.AskID,
		Schedules: n.Schedules, Usage: n.Usage || isUsage(n),
	}
	if isUsage(n) {
		m.ReplaceKey = namelessKey(usageReplaceKey(n))
	}
	return m
}

// namelessKey is the ReplaceKey that stands for the limit window's key.
func namelessKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return usageKeyPrefix + hex.EncodeToString(sum[:8])
}

// reducedTo is r without what content leaves out, when r was sent with
// more: its body, its title but for what ContentProject allows (nothing of
// one sent by a stagent that kept no ProjectTitle) and at ContentMinimal a
// limit window's names. What marking it resolved writes is then no more than that.
func (r chatRef) reducedTo(content string) chatRef {
	from := contentOf(r.Content)
	if from == content || content == wire.ContentFull || from == wire.ContentMinimal {
		return r
	}
	r.Content, r.Body = content, ""
	r.Title, r.ProjectTitle = cmp.Or(r.ProjectTitle, minimalTitle), ""
	if content == wire.ContentMinimal {
		r.Title = minimalTitle
		r.Link = namelessLink(r.Link)
		sessions := make([]string, len(r.Sessions))
		for i, id := range r.Sessions {
			if strings.HasPrefix(id, usageKeyPrefix) {
				id = namelessKey(id)
			}
			sessions[i] = id
		}
		r.Sessions = sessions
	}
	return r
}

// namelessLink is a PageURLOf link with a limit window's u=<harness>
// emptied.
func namelessLink(link string) string {
	page, fragment, _ := strings.Cut(link, "#")
	v, err := url.ParseQuery(fragment)
	if err != nil || !v.Has("u") {
		return link
	}
	v.Set("u", "")
	return page + "#" + v.Encode()
}
