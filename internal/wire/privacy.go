package wire

// ---------------------------------------------------------------------------
// Privacy permissions (権限): whether macOS lets the processes stagent
// starts in the GUI login session (holders and what runs in them) use what
// its privacy settings (TCC) guard.

// MethodPrivacyStatus is served by the bridge (its own queue): the
// permissions stagent has on this Mac ({} → PrivacyStatusResult). It only
// reads, and never makes macOS ask the user.
const MethodPrivacyStatus = "privacy.status"

// Services of PrivacyService.Service.
const (
	PrivacyFullDiskAccess  = "full_disk_access"
	PrivacyScreenRecording = "screen_recording"
)

// Statuses of PrivacyService.Status.
const (
	PrivacyGranted = "granted"
	PrivacyDenied  = "denied"
	PrivacyUnknown = "unknown"
)

// PrivacyStatusResult answers privacy.status. Services is empty (never
// null) on any OS but macOS. Executable is the file the GUI-session job
// runs, symlinks resolved; AppPath the .app bundle it is in, absent when it
// is in none.
type PrivacyStatusResult struct {
	Services   []PrivacyService `json:"services"`
	Executable string           `json:"executable,omitempty"`
	AppPath    string           `json:"app_path,omitempty"`
}

// PrivacyService is one permission and whether stagent has it.
type PrivacyService struct {
	Service string `json:"service"`
	Status  string `json:"status"`
}
