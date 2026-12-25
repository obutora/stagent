package daemon

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/fsutil"
	"github.com/obutora/stagent/internal/wire"
)

// Nicknames (呼び名). A session's nickname is the user's name for it
// (session.set_nickname), carried in Session.Nickname while the session is
// listed. The daemon keeps those of live sessions in
// <root>/state/nicknames.json, written at each change, so that a holder
// registering again after a daemon restart (an update included) gets its
// nickname back; at its start the daemon keeps only the entries whose
// holder still answers. A session's entry goes when it ends. The records of
// the sessions' agents (agents.json) carry the nickname too: a stopped
// agent keeps it, and the session stopped.resume starts for it takes it
// over. The holder learns it (holder.nickname) to answer session.info.
//
// A session with no nickname gets one from its agent's first prompt
// (naming.auto, on by default; Session.nickname_auto): the prompt's first
// line, clipped to nicknameMax. It is given once per session, never over a
// nickname, and never after the user set or removed one; a command ("/clear")
// names nothing, the prompt after it does.
//
// Whether a session's nickname is settled (a nickname was set or removed,
// or a prompt came that names) is kept with it, so that a daemon restart
// gives no nickname to a session the user took one from.
//
// Muting (session.set_muted) is kept the same way: Session.muted while the
// session is listed, its id in nicknames.json while it lives. So are the
// groups the user puts it into (groups.go).

// nicknameMax is how many characters (code points) a nickname may have.
const nicknameMax = 40

// nicknamesFile is the document stored in nicknames.json: the nicknames by
// session id, the ids of those the daemon gave (Auto), of the sessions
// whose nickname is settled (Named) and of the muted sessions (Muted), and
// the groups of the sessions the user placed (Groups).
type nicknamesFile struct {
	Nicknames map[string]string `json:"nicknames"`
	Auto      []string          `json:"auto,omitempty"`
	Named     []string          `json:"named,omitempty"`
	Muted     []string          `json:"muted,omitempty"`

	Groups map[string][]wire.SessionGroup `json:"groups,omitempty"`
}

func loadNicknames(path string) (nicknamesFile, error) {
	var f nicknamesFile
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(b, &f)
	return f, err
}

// saveNicknamesLocked writes nicknames.json (0600, atomically); the
// nicknames stay in memory when it cannot be written.
func (d *Daemon) saveNicknamesLocked() {
	f := nicknamesFile{Nicknames: d.nicknames, Auto: sortedIDs(d.autoNamed), Named: sortedIDs(d.settled), Muted: sortedIDs(d.muted), Groups: d.groups}
	b, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(d.layout.Nicknames, b)
	}
	if err != nil {
		d.logf("daemon: nicknames: %v", err)
	}
}

func sortedIDs(set map[string]bool) []string {
	return slices.Sorted(maps.Keys(set))
}

// restoreNicknames reads nicknames.json at the daemon's start and keeps the
// nicknames, the settled names, the mutings and the groups of the sessions whose
// holder still answers: they register again.
func (d *Daemon) restoreNicknames() {
	saved, err := loadNicknames(d.layout.Nicknames)
	if err != nil {
		d.logf("daemon: nicknames: %v (starting without nicknames)", err)
	}
	answers := map[string]bool{}
	live := func(id string) bool {
		a, ok := answers[id]
		if !ok {
			a = id != "" && d.holderAnswers(id)
			answers[id] = a
		}
		return a
	}
	for id, nick := range saved.Nicknames {
		if checked, err := checkNickname(nick); err == nil && checked == nick && nick != "" && live(id) {
			d.nicknames[id] = nick
		}
	}
	for _, id := range saved.Auto {
		if d.nicknames[id] != "" {
			d.autoNamed[id] = true
		}
	}
	for _, id := range saved.Named {
		if live(id) {
			d.settled[id] = true
		}
	}
	for _, id := range saved.Muted {
		if live(id) {
			d.muted[id] = true
		}
	}
	for id, groups := range saved.Groups {
		if checkGroups(groups) == nil && live(id) {
			d.groups[id] = groups
		}
	}
	if len(d.nicknames) != len(saved.Nicknames) || len(d.autoNamed) != len(saved.Auto) ||
		len(d.settled) != len(saved.Named) || len(d.muted) != len(saved.Muted) || len(d.groups) != len(saved.Groups) {
		d.saveNicknamesLocked()
	}
}

// checkNickname trims raw and checks it: one line, no control characters,
// nicknameMax characters at most. "" removes the nickname.
func checkNickname(raw string) (string, error) {
	nick := strings.TrimSpace(raw)
	if strings.ContainsFunc(nick, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) {
		return "", wire.Errorf(wire.ErrBadRequest, "%s: nickname has a line break or a control character", wire.MethodSessionSetNickname)
	}
	if utf8.RuneCountInString(nick) > nicknameMax {
		return "", wire.Errorf(wire.ErrBadRequest, "%s: nickname is longer than %d characters", wire.MethodSessionSetNickname, nicknameMax)
	}
	return nick, nil
}

// setNickname sets or removes (an empty nickname) the nickname of session
// p.ID and pushes the session. A session that ended but is still listed
// keeps it in the list only.
func (d *Daemon) setNickname(p wire.SessionNicknameParams) error {
	if p.ID == "" {
		return wire.Errorf(wire.ErrBadRequest, "%s: id is empty", wire.MethodSessionSetNickname)
	}
	nick, err := checkNickname(p.Nickname)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil {
		return wire.Errorf(wire.ErrNotFound, "no session %s", p.ID)
	}
	s.named = true // the user's: no name from a prompt after it
	if !s.ended {
		d.storeSettledLocked(s.s.ID, true)
	}
	if s.s.Nickname == nick && !s.s.NicknameAuto {
		return nil
	}
	s.s.Nickname, s.s.NicknameAuto = nick, false
	if !s.ended {
		d.storeNicknameLocked(s.s.ID, nick, false)
		d.sendNicknameLocked(s)
	}
	d.sessionChangedLocked(s)
	return nil
}

// nameFromPromptLocked gives s a nickname from prompt, a prompt its agent
// got (see the top of this file), and reports a change.
func (d *Daemon) nameFromPromptLocked(s *session, prompt string) bool {
	if s.named {
		return false
	}
	name := promptName(prompt)
	if name == "" {
		return false
	}
	s.named = true
	if !s.ended {
		d.storeSettledLocked(s.s.ID, true)
	}
	if !*d.eff.Naming.Auto || s.s.Nickname != "" || s.s.ScheduleID != "" || s.ended {
		return false
	}
	s.s.Nickname, s.s.NicknameAuto = name, true
	d.storeNicknameLocked(s.s.ID, name, true)
	d.sendNicknameLocked(s)
	return true
}

// promptName is the nickname a prompt gives: its first line that is not
// blank, its spaces collapsed, without control and format characters,
// clipped to nicknameMax; "" for none or a command ("/clear").
func promptName(prompt string) string {
	for line := range strings.Lines(prompt) {
		line = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
				return ' '
			}
			return r
		}, line)), " ")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			return ""
		}
		if utf8.RuneCountInString(line) > nicknameMax {
			line = strings.TrimSpace(cutRunes(line, nicknameMax-1)) + "…"
		}
		return line
	}
	return ""
}

// storeNicknameLocked keeps nick ("": none) as live session id's nickname
// in nicknames.json, auto when the daemon gave it.
func (d *Daemon) storeNicknameLocked(id, nick string, auto bool) {
	auto = auto && nick != ""
	if d.nicknames[id] == nick && d.autoNamed[id] == auto {
		return
	}
	if nick == "" {
		delete(d.nicknames, id)
	} else {
		d.nicknames[id] = nick
	}
	if auto {
		d.autoNamed[id] = true
	} else {
		delete(d.autoNamed, id)
	}
	d.saveNicknamesLocked()
}

// storeSettledLocked keeps whether live session id's nickname is settled
// in nicknames.json.
func (d *Daemon) storeSettledLocked(id string, settled bool) {
	if d.settled[id] == settled {
		return
	}
	if settled {
		d.settled[id] = true
	} else {
		delete(d.settled, id)
	}
	d.saveNicknamesLocked()
}

// setMuted mutes or unmutes session p.ID and pushes the session. Muting
// drops the pushes it still holds back and clears the one on the phone.
func (d *Daemon) setMuted(p wire.SessionMutedParams) error {
	if p.ID == "" {
		return wire.Errorf(wire.ErrBadRequest, "%s: id is empty", wire.MethodSessionSetMuted)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[p.ID]
	if s == nil {
		return wire.Errorf(wire.ErrNotFound, "no session %s", p.ID)
	}
	if s.s.Muted == p.Muted {
		return nil
	}
	s.s.Muted = p.Muted
	if p.Muted {
		d.settlePushLocked(s)
	}
	if !s.ended {
		d.storeMutedLocked(s.s.ID, p.Muted)
	}
	d.sessionChangedLocked(s)
	return nil
}

// storeMutedLocked keeps whether live session id is muted in
// nicknames.json.
func (d *Daemon) storeMutedLocked(id string, muted bool) {
	if d.muted[id] == muted {
		return
	}
	if muted {
		d.muted[id] = true
	} else {
		delete(d.muted, id)
	}
	d.saveNicknamesLocked()
}

// sendNicknameLocked tells the holder of s its nickname (holder.nickname).
func (d *Daemon) sendNicknameLocked(s *session) {
	if s.holder == nil || s.holder.c == nil {
		return
	}
	s.holder.outLocked().push(notification(wire.MethodHolderNickname, wire.SessionNicknameParams{ID: s.s.ID, Nickname: s.s.Nickname}))
}
