package wire

// Program status (OSC 7501): a program tells the terminal what it is doing.
// The holder keeps the records the session's programs report and puts them
// on the session (Session.Program); PROTOCOL.md "Program status".

// Record states a program reports (StatusRecord.State).
const (
	ProgramIdle    = "idle"
	ProgramWorking = "working"
	ProgramDone    = "done"
	ProgramBlocked = "blocked"
	ProgramError   = "error"
)

// What a blocked record waits for (StatusRecord.Kind).
const (
	ProgramKindPermission = "permission"
	ProgramKindQuestion   = "question"
	ProgramKindAuth       = "auth"
)

// ProgramStatus is the records a session's programs reported (OSC 7501,
// and OSC 9;4 progress until the first OSC 7501 report), as the session
// shows them. Root is the record a report without an id addresses
// (omitted: none); Children are the records with an id, by id, at most
// MaxProgramChildren of them (the ones that need the user first).
type ProgramStatus struct {
	Root     *StatusRecord  `json:"root,omitempty"`
	Children []StatusRecord `json:"children,omitempty"`
}

// MaxProgramChildren bounds ProgramStatus.Children.
const MaxProgramChildren = 32

// StatusRecord is one record: what the last report for its id said.
type StatusRecord struct {
	// ID is the record's path ("build/test" is a child of "build"); empty
	// for the root record.
	ID    string `json:"id,omitempty"`
	State string `json:"state"`
	// Kind is what a blocked record waits for (omitted: not said).
	Kind string `json:"kind,omitempty"`
	// App identifies the program ("terraform"), taken from the nearest
	// ancestor when the record has none (omitted: none).
	App string `json:"app,omitempty"`
	// Title labels the record; Msg is the one line of what it is doing,
	// waiting for or finished (both omitted: none). Single line, no
	// control or invisible formatting characters.
	Title string `json:"title,omitempty"`
	Msg   string `json:"msg,omitempty"`
	// Progress is 0–100 with working and blocked (omitted:
	// indeterminate).
	Progress *int `json:"progress,omitempty"`
	// Since is when the record entered its state (unix ms, host clock).
	Since int64 `json:"since"`
}

// Empty reports whether p holds no record.
func (p *ProgramStatus) Empty() bool {
	return p == nil || p.Root == nil && len(p.Children) == 0
}
