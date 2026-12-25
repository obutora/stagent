package wire

// ---------------------------------------------------------------------------
// Suggestions (やることの提案, since 0.38.0): at the times the user chose, a
// coding agent of the host reads the first and the last exchange of the
// recent conversations and names what to do next. The daemon keeps the
// settings as its one schedule of kind ScheduleKindSuggest (never in
// schedule.list) and the suggestions in <root>/state/suggestions.json.

// Suggestion methods (see PROTOCOL.md). Served by the daemon where it
// serves schedules (CapSchedules); all but suggestion.get are refused to
// coding agents. Each answers the SuggestionState.
const (
	MethodSuggestionGet       = "suggestion.get"       // {} → SuggestionState
	MethodSuggestionConfigure = "suggestion.configure" // SuggestionConfigureParams → SuggestionState
	MethodSuggestionRunNow    = "suggestion.run_now"   // {} → SuggestionState
	MethodSuggestionDismiss   = "suggestion.dismiss"   // SuggestionRef → SuggestionState

	// NotifySuggestionChanged (daemon → app): the settings, the newest run
	// or the suggestions changed (SuggestionState).
	NotifySuggestionChanged = "suggestion.changed"
)

// ReasonSuggestion is the NotificationData.Reason of new suggestions, and of
// a run that could not make them. It names no session: its links carry sg=1.
const ReasonSuggestion = "suggestion"

// ScheduleKindSuggest is the daemon's own schedule that makes suggestions;
// schedule.* neither lists nor takes it.
const ScheduleKindSuggest = "suggest"

// EveryTimes: at each of ScheduleWhen.Times, on ScheduleWhen.Days (every
// day when there are none). Of a ScheduleKindSuggest schedule only.
const EveryTimes = "times"

const (
	// SuggestionTimesMax bounds SuggestionSettings.Times.
	SuggestionTimesMax = 12
	// SuggestionsMax is how many suggestions one run makes at most.
	SuggestionsMax = 5
)

// SuggestionSettings is when suggestions are made, and by what.
type SuggestionSettings struct {
	Enabled bool `json:"enabled"`
	// Harness is the agent that makes them (ScheduleHarnesses).
	Harness string `json:"harness"`
	// Times ("HH:MM", 1 … SuggestionTimesMax) are the times of the day, on
	// the clock of TZ (an IANA name); Days the weekdays (0 Sunday … 6
	// Saturday; none: every day).
	Times []string `json:"times"`
	Days  []int    `json:"days,omitempty"`
	TZ    string   `json:"tz"`
	// Lang is the language they are written in: the app's (en, ja, ko, zh,
	// zh_Hant, vi; another one: English).
	Lang string `json:"lang,omitempty"`
	// Notify pushes a notification when there are new ones.
	Notify bool `json:"notify"`
}

type SuggestionConfigureParams struct {
	Settings SuggestionSettings `json:"settings"`
}

// SuggestionRef names a suggestion (suggestion.dismiss).
type SuggestionRef struct {
	ID string `json:"id"`
}

// Suggestion is one thing to do next, about one conversation.
type Suggestion struct {
	ID    string `json:"id"` // 16 lowercase hex chars
	Title string `json:"title"`
	// Reason says why, Prompt is what to send to the conversation's agent:
	// the app offers it in the input, the user sends it.
	Reason string `json:"reason,omitempty"`
	Prompt string `json:"prompt"`
	// The conversation, as conversations.list has it.
	Harness           string `json:"harness"`
	ConversationID    string `json:"conversation_id"`
	ConversationTitle string `json:"conversation_title,omitempty"`
	Cwd               string `json:"cwd"`
	Path              string `json:"path"`
	LiveSessionID     string `json:"live_session_id,omitempty"`
}

// SuggestionState is all there is to show about suggestions.
type SuggestionState struct {
	// Settings are omitted until suggestion.configure.
	Settings *SuggestionSettings `json:"settings,omitempty"`
	// NextAt is when they are made next (unix ms; omitted: not enabled),
	// NextOffset the UTC offset in seconds of the settings' tz then,
	// TZOffset the one now.
	NextAt     int64 `json:"next_at,omitempty"`
	NextOffset *int  `json:"next_offset,omitempty"`
	TZOffset   int   `json:"tz_offset"`
	// LastRun is the newest run (omitted: none yet; Result running while
	// it runs), RetryAt when it is tried again.
	LastRun *ScheduleRun `json:"last_run,omitempty"`
	RetryAt int64        `json:"retry_at,omitempty"`
	// Suggestions, the most important first, were made at MadeAt (unix ms;
	// omitted: never). One goes when it is dismissed or the user wrote in
	// its conversation since; the next run replaces them all.
	MadeAt      int64        `json:"made_at,omitempty"`
	Suggestions []Suggestion `json:"suggestions"`
}
