package daemon

import (
	"encoding/json"
	"errors"
	"os"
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

// nicknameMax is how many characters (code points) a nickname may have.
const nicknameMax = 40

// nicknamesFile is the document stored in nicknames.json: the nicknames by
// session id.
type nicknamesFile struct {
	Nicknames map[string]string `json:"nicknames"`
}

func loadNicknames(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f nicknamesFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return f.Nicknames, nil
}

// saveNicknamesLocked writes nicknames.json (0600, atomically); the
// nicknames stay in memory when it cannot be written.
func (d *Daemon) saveNicknamesLocked() {
	f := nicknamesFile{Nicknames: d.nicknames}
	b, err := json.MarshalIndent(f, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(d.layout.Nicknames, b)
	}
	if err != nil {
		d.logf("daemon: nicknames: %v", err)
	}
}

// restoreNicknames reads nicknames.json at the daemon's start and keeps the
// nicknames of the sessions whose holder still answers: they register
// again.
func (d *Daemon) restoreNicknames() {
	saved, err := loadNicknames(d.layout.Nicknames)
	if err != nil {
		d.logf("daemon: nicknames: %v (starting without nicknames)", err)
	}
	for id, nick := range saved {
		if checked, err := checkNickname(nick); id != "" && err == nil && checked == nick && nick != "" && d.holderAnswers(id) {
			d.nicknames[id] = nick
		}
	}
	if len(d.nicknames) != len(saved) {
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
	if s.s.Nickname == nick {
		return nil
	}
	s.s.Nickname = nick
	if !s.ended {
		d.storeNicknameLocked(s.s.ID, nick)
		d.sendNicknameLocked(s)
	}
	d.sessionChangedLocked(s)
	return nil
}

// storeNicknameLocked keeps nick ("": none) as live session id's nickname
// in nicknames.json.
func (d *Daemon) storeNicknameLocked(id, nick string) {
	if d.nicknames[id] == nick {
		return
	}
	if nick == "" {
		delete(d.nicknames, id)
	} else {
		d.nicknames[id] = nick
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
