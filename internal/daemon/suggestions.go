package daemon

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/notify"
	"github.com/obutora/stagent/internal/schedagent"
	"github.com/obutora/stagent/internal/schedule"
	"github.com/obutora/stagent/internal/suggest"
	"github.com/obutora/stagent/internal/transcript"
	"github.com/obutora/stagent/internal/wire"
)

// Suggestions (やることの提案): the one schedule of kind suggest, kept with
// the others (schedules.json) but not listed by schedule.*. Before its run
// starts, the daemon writes the first and the last exchange of the recent
// conversations to SuggestDir/conversations.md, where the run's agent reads
// them (a file and not its command line, which other users of the host can
// see); the agent's reply names the suggestions, kept in suggestions.json
// until the next run.

const (
	// suggestWithin and suggestConversations bound what is looked at: the
	// newest conversations written to since.
	suggestWithin        = 7 * 24 * time.Hour
	suggestConversations = 20
	// dismissedFor is how long a dismissed suggestion is remembered: past
	// suggestWithin its conversation is looked at only once the user wrote
	// in it again.
	dismissedFor = 30 * 24 * time.Hour
	// suggestRefsFile holds the conversations of the document (suggestRef),
	// for the reply to a run that outlives the daemon.
	suggestRefsFile = "refs.json"
)

// suggestRef is a conversation as it was when it was suggested from.
// UserKey (transcript.Ends) changes when the user writes in it again.
type suggestRef struct {
	Harness string `json:"harness"`
	ID      string `json:"id"`
	UserKey string `json:"user_key"`
	Title   string `json:"title,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Path    string `json:"path,omitempty"`
}

func (r suggestRef) key() conversationKey { return conversationKey{r.Harness, r.ID} }

// actedOn: the user wrote in the conversation since, or it is gone.
func (r suggestRef) actedOn() bool {
	key, ok, err := transcript.LastUserKey(r.Path, r.Harness)
	return errors.Is(err, fs.ErrNotExist) || err == nil && ok && key != r.UserKey
}

type suggestionRec struct {
	ID     string     `json:"id"`
	Title  string     `json:"title"`
	Reason string     `json:"reason,omitempty"`
	Prompt string     `json:"prompt"`
	Ref    suggestRef `json:"conversation"`

	// live is the session that carries the conversation as the watchers
	// know it.
	live string
}

type dismissedRec struct {
	Harness string `json:"harness"`
	ID      string `json:"id"`
	UserKey string `json:"user_key"`
	At      int64  `json:"at"` // unix ms
}

// suggestionsFile is suggestions.json.
type suggestionsFile struct {
	MadeAt      int64           `json:"made_at,omitempty"`
	Suggestions []suggestionRec `json:"suggestions"`
	Dismissed   []dismissedRec  `json:"dismissed,omitempty"`
}

func loadSuggestions(path string) (f suggestionsFile, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return suggestionsFile{}, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		return suggestionsFile{}, err
	}
	return f, nil
}

func (d *Daemon) saveSuggestionsLocked() {
	b, err := json.MarshalIndent(d.suggestions, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(d.layout.Suggestions, b)
	}
	if err != nil {
		d.logf("daemon: suggestions: %v", err)
	}
}

func (d *Daemon) suggestScheduleLocked() *wire.Schedule {
	for _, s := range d.schedules {
		if s.Kind == wire.ScheduleKindSuggest {
			return s
		}
	}
	return nil
}

func (d *Daemon) suggestionStateLocked() wire.SuggestionState {
	st := wire.SuggestionState{MadeAt: d.suggestions.MadeAt, Suggestions: []wire.Suggestion{}}
	if s := d.suggestScheduleLocked(); s != nil {
		st.Settings = &wire.SuggestionSettings{
			Enabled: s.State == wire.ScheduleActive, Harness: s.Harness, Times: s.When.Times, Days: s.When.Days,
			TZ: s.TZ, Lang: s.Lang, Notify: s.Notify != wire.ScheduleNotifyOff,
		}
		e := d.entryLocked(s)
		st.NextAt, st.NextOffset, st.TZOffset, st.LastRun, st.RetryAt = e.NextAt, e.NextOffset, e.TZOffset, e.LastRun, e.RetryAt
	}
	live := d.liveConversationsLocked()
	for _, r := range d.suggestions.Suggestions {
		out := wire.Suggestion{
			ID: r.ID, Title: r.Title, Reason: r.Reason, Prompt: r.Prompt,
			Harness: r.Ref.Harness, ConversationID: r.Ref.ID, ConversationTitle: r.Ref.Title, Cwd: r.Ref.Cwd, Path: r.Ref.Path,
		}
		if s := live[r.Ref.key()]; s != nil {
			out.LiveSessionID = s.s.ID
		}
		st.Suggestions = append(st.Suggestions, out)
	}
	return st
}

func (d *Daemon) suggestionsChangedLocked() wire.SuggestionState {
	st := d.suggestionStateLocked()
	for i, s := range st.Suggestions {
		d.suggestions.Suggestions[i].live = s.LiveSessionID
	}
	d.broadcastLocked(wire.NotifySuggestionChanged, st)
	return st
}

// suggestionsLiveLocked tells the watchers when a session took up or left
// the conversation of a suggestion.
func (d *Daemon) suggestionsLiveLocked() {
	if len(d.suggestions.Suggestions) == 0 {
		return
	}
	live := d.liveConversationsLocked()
	if slices.ContainsFunc(d.suggestions.Suggestions, func(r suggestionRec) bool {
		id := ""
		if s := live[r.Ref.key()]; s != nil {
			id = s.s.ID
		}
		return id != r.live
	}) {
		d.suggestionsChangedLocked()
	}
}

// suggestionGet answers the suggestions but those the user has acted on:
// their conversation has a newer message of the user, or is gone.
func (d *Daemon) suggestionGet() wire.SuggestionState {
	d.mu.Lock()
	made := slices.Clone(d.suggestions.Suggestions)
	d.mu.Unlock()
	acted := map[string]bool{}
	for _, r := range made {
		if r.Ref.actedOn() {
			acted[r.ID] = true
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dropSuggestionsLocked(func(r suggestionRec) bool { return acted[r.ID] }) {
		return d.suggestionsChangedLocked()
	}
	return d.suggestionStateLocked()
}

// suggestionTakenUpLocked: the agent of s went to work, so what was
// suggested about its conversation is no longer to do.
func (d *Daemon) suggestionTakenUpLocked(s *session) {
	k := conversationKey{s.s.Harness, s.s.ConversationID}
	if d.dropSuggestionsLocked(func(r suggestionRec) bool { return r.Ref.key() == k }) {
		d.suggestionsChangedLocked()
	}
}

// dropSuggestionsLocked removes the suggestions drop tells; false when
// there were none.
func (d *Daemon) dropSuggestionsLocked(drop func(suggestionRec) bool) bool {
	n := len(d.suggestions.Suggestions)
	d.suggestions.Suggestions = slices.DeleteFunc(d.suggestions.Suggestions, drop)
	if len(d.suggestions.Suggestions) == n {
		return false
	}
	d.saveSuggestionsLocked()
	return true
}

// suggestionConfigure saves when suggestions are made and by what. Turned
// off, the ones there are go. A running run goes on as it started.
func (d *Daemon) suggestionConfigure(set wire.SuggestionSettings) (wire.SuggestionState, error) {
	const method = wire.MethodSuggestionConfigure
	s, err := schedule.NewSuggest(set, d.layout.SuggestDir)
	if err != nil {
		return wire.SuggestionState{}, wire.Errorf(wire.ErrBadRequest, "%s: %v", method, err)
	}
	now := d.now()
	s.ID, s.CreatedAt, s.LastAt = wire.NewSessionID(), now.UnixMilli(), now.UnixMilli()
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := d.suggestScheduleLocked()
	if cur != nil && set.Enabled {
		if start, ok := d.dueLocked(cur, now); ok {
			go d.startRun(start)
		}
	}
	prev := slices.Clone(d.schedules)
	if cur != nil {
		s.ID, s.CreatedAt, s.ProblemSent, s.Extra = cur.ID, cur.CreatedAt, cur.ProblemSent, cur.Extra
		d.schedules = slices.DeleteFunc(d.schedules, func(o *wire.Schedule) bool { return o == cur })
	}
	d.schedules = append(d.schedules, &s)
	if err := d.saveSchedulesLocked(); err != nil {
		d.schedules = prev
		return wire.SuggestionState{}, wire.Errorf(wire.ErrInternal, "schedules: %v", err)
	}
	delete(d.retryWaits, s.ID)
	d.planLocked(&s, now)
	if !set.Enabled {
		d.dropSuggestionsLocked(func(suggestionRec) bool { return true })
	}
	return d.suggestionsChangedLocked(), nil
}

func (d *Daemon) suggestionRunNow() (wire.SuggestionState, error) {
	const method = wire.MethodSuggestionRunNow
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.suggestScheduleLocked()
	if s == nil || s.State != wire.ScheduleActive {
		return wire.SuggestionState{}, wire.Errorf(wire.ErrBadRequest, "%s: suggestions are off", method)
	}
	if _, err := d.runNowLocked(method, s); err != nil {
		return wire.SuggestionState{}, err
	}
	return d.suggestionStateLocked(), nil
}

// suggestionDismiss removes a suggestion; its conversation is not suggested
// from again until the user writes in it.
func (d *Daemon) suggestionDismiss(id string) (wire.SuggestionState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.suggestions.Suggestions, func(r suggestionRec) bool { return r.ID == id })
	if i < 0 {
		return wire.SuggestionState{}, wire.Errorf(wire.ErrNotFound, "%s: no suggestion %q", wire.MethodSuggestionDismiss, id)
	}
	ref, now := d.suggestions.Suggestions[i].Ref, d.now()
	d.suggestions.Dismissed = append(slices.DeleteFunc(d.suggestions.Dismissed, func(r dismissedRec) bool {
		return r.Harness == ref.Harness && r.ID == ref.ID || now.Sub(time.UnixMilli(r.At)) > dismissedFor
	}), dismissedRec{Harness: ref.Harness, ID: ref.ID, UserKey: ref.UserKey, At: now.UnixMilli()})
	d.dropSuggestionsLocked(func(r suggestionRec) bool { return r.ID == id })
	return d.suggestionsChangedLocked(), nil
}

// prepareSuggestRun writes what the agent of run r reads and returns the
// agent schedule that has it read; ok is false when the run ended here:
// there is nothing to suggest from, or it could not be written.
func (d *Daemon) prepareSuggestRun(r runStart) (s wire.Schedule, ok bool) {
	refs, err := d.writeSuggestDocument(r.s.TZ)
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pendingRuns[r.run.RunID]
	if p == nil {
		return r.s, false
	}
	p.preparing, p.since = false, time.Now()
	switch {
	case err != nil:
		d.endRunLocked(r.run.RunID, wire.RunFailed, nil, err.Error())
		return r.s, false
	case len(refs) == 0:
		if cur := d.scheduleLocked(r.s.ID); cur != nil && cur.State == wire.ScheduleActive {
			d.setSuggestionsLocked(nil)
		}
		d.endRunLocked(r.run.RunID, wire.RunSucceeded, nil, "")
		return r.s, false
	}
	s = r.s
	s.Kind, s.Prompt = wire.ScheduleKindAgent, suggest.Prompt(s.Lang)
	return s, true
}

// writeSuggestDocument writes the document and its conversations (refs) to
// SuggestDir, on the clock of tz.
func (d *Daemon) writeSuggestDocument(tz string) ([]suggestRef, error) {
	loc, err := schedule.Location(tz)
	if err != nil {
		return nil, err
	}
	cs, err := d.suggestConversations()
	if err != nil {
		return nil, err
	}
	doc, n := suggest.Document(cs, d.now(), loc)
	refs := make([]suggestRef, n)
	for i, c := range cs[:n] {
		refs[i] = suggestRef{Harness: c.Harness, ID: c.ID, UserKey: c.Ends.LastUserKey, Title: c.Title, Cwd: c.Cwd, Path: c.Path}
	}
	b, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	return refs, errors.Join(
		fsutil.WriteFileAtomic(filepath.Join(d.layout.SuggestDir, suggest.DocumentFile), []byte(doc)),
		fsutil.WriteFileAtomic(filepath.Join(d.layout.SuggestDir, suggestRefsFile), b))
}

// suggestConversations are the conversations to suggest from, newest first:
// not those an agent works in now, nor those whose suggestion was dismissed
// with nothing written by the user since.
func (d *Daemon) suggestConversations() ([]suggest.Conversation, error) {
	list, err := d.conversations(wire.ConversationsListParams{})
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	working := map[conversationKey]bool{}
	for k, s := range d.liveConversationsLocked() {
		working[k] = s.s.State == wire.StateWorking
	}
	dismissed := map[conversationKey]string{}
	for _, r := range d.suggestions.Dismissed {
		dismissed[conversationKey{r.Harness, r.ID}] = r.UserKey
	}
	d.mu.Unlock()
	oldest := d.now().Add(-suggestWithin).UnixMilli()
	var out []suggest.Conversation
	for _, c := range list.Conversations {
		if c.UpdatedAt < oldest || len(out) == suggestConversations {
			break
		}
		k := conversationKey{c.Harness, c.ID}
		if working[k] {
			continue
		}
		ends, ok, err := transcript.ReadEnds(c.Path, c.Harness)
		if err != nil {
			d.logf("daemon: suggestions: %v", err)
		}
		if ok && dismissed[k] != ends.LastUserKey {
			out = append(out, suggest.Conversation{Conversation: c, Ends: ends})
		}
	}
	return out, nil
}

// suggestRunEndedLocked takes the suggestions of the reply o of a run of s;
// the run failed when there is no list of them in it. What the run's record
// keeps has nothing of the reply.
func (d *Daemon) suggestRunEndedLocked(s *wire.Schedule, o schedagent.Outcome) schedagent.Outcome {
	reply := o.Summary
	o.Summary = ""
	b, err := os.ReadFile(filepath.Join(d.layout.SuggestDir, suggestRefsFile))
	if o.Result == wire.RunFailed || s.State != wire.ScheduleActive {
		return o
	}
	var refs []suggestRef
	if err == nil {
		err = json.Unmarshal(b, &refs)
	}
	var picked []suggest.Picked
	if err == nil {
		picked, err = suggest.Parse(reply, len(refs))
	}
	if err != nil {
		o.Result, o.Error, o.Unjudged = wire.RunFailed, err.Error(), false
		return o
	}
	// It answered; that it was refused something else on the way is no
	// problem of the suggestions.
	o.Result, o.Denials = wire.RunSucceeded, 0
	// What the user did while it ran counts as after.
	live := d.liveConversationsLocked()
	var recs []suggestionRec
	for _, p := range picked {
		ref := refs[p.Index]
		if s := live[ref.key()]; s != nil && s.s.State == wire.StateWorking || d.dismissedLocked(ref) || ref.actedOn() {
			continue
		}
		recs = append(recs, suggestionRec{ID: wire.NewSessionID(), Title: p.Title, Reason: p.Reason, Prompt: p.Prompt, Ref: ref})
	}
	d.setSuggestionsLocked(recs)
	return o
}

// dismissedLocked: the suggestion about r was dismissed, and the user wrote
// nothing there since.
func (d *Daemon) dismissedLocked(r suggestRef) bool {
	return slices.ContainsFunc(d.suggestions.Dismissed, func(x dismissedRec) bool {
		return x.Harness == r.Harness && x.ID == r.ID && x.UserKey == r.UserKey
	})
}

// removeSuggestDocument removes what a run's agent read, once it ended.
func (d *Daemon) removeSuggestDocument() {
	for _, name := range []string{suggest.DocumentFile, suggestRefsFile} {
		if err := os.Remove(filepath.Join(d.layout.SuggestDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			d.logf("daemon: suggestions: %v", err)
		}
	}
}

func (d *Daemon) setSuggestionsLocked(recs []suggestionRec) {
	d.suggestions.MadeAt, d.suggestions.Suggestions = d.now().UnixMilli(), recs
	d.saveSuggestionsLocked()
}

// notifySuggestionsLocked notifies of what run r of s made, if anything, and
// of the first run in a row that failed. The phrases say how many
// suggestions there are, never what they are.
func (d *Daemon) notifySuggestionsLocked(s *wire.Schedule, r wire.ScheduleRun) {
	if r.Result == wire.RunSkippedOverlap || s.State != wire.ScheduleActive {
		return
	}
	lang, made, problem := d.eff.Notify.Lang, len(d.suggestions.Suggestions), r.Result != wire.RunSucceeded
	send := made > 0
	if problem {
		send = !s.ProblemSent
	}
	if s.ProblemSent != problem {
		s.ProblemSent = problem
		d.saveSchedulesOrLogLocked(s)
	}
	if !send || s.Notify == wire.ScheduleNotifyOff {
		return
	}
	n := wire.NotificationData{
		Title: notify.Text(lang, notify.PhraseSuggestions), Reason: wire.ReasonSuggestion,
		Level: wire.LevelInfo, Body: notify.Text(lang, notify.PhraseSuggestionsMade, made),
	}
	if problem {
		n.Level, n.Body = wire.LevelWarn, runBody(lang, s.Harness, r, false)
	}
	d.notifyOfRunLocked(n, r.SessionID)
}
