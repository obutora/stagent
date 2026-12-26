package daemon

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/wire"
)

// The groups (グループ) the user puts sessions into, in the desktop app's
// list and in the phone app's tabs. Each session carries the groups around
// it, outermost first (Session.Groups, set with session.set_groups), so that
// every app shows the same groups; a group whose sessions run on several
// hosts has one id on all of them, and no host learns of the others. The
// daemon only keeps and passes them on, in nicknames.json like the
// nicknames: across its restarts while the session lives, dropped when it
// ends. A stopped agent or shell has them until its session is resumed,
// which takes them over (takeOverLocked); until then it is placed by its old
// session's id.
//
// A session nobody placed (nil) differs from one the user took out of its
// groups (empty): an app gives the first the group it has for it, and takes
// the second out of its own.

const (
	// groupDepthMax is how many groups may be around a session.
	groupDepthMax = 16
	// groupIDMax and groupNameMax bound a group's id (bytes) and name
	// (code points), groupColorMax its color (bytes).
	groupIDMax    = 64
	groupNameMax  = 100
	groupColorMax = 32
)

func checkGroups(groups []wire.SessionGroup) error {
	if len(groups) > groupDepthMax {
		return wire.Errorf(wire.ErrBadRequest, "%s: more than %d groups around a session", wire.MethodSessionSetGroups, groupDepthMax)
	}
	control := func(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }
	for i, g := range groups {
		switch {
		case g.ID == "" || len(g.ID) > groupIDMax || control(g.ID):
			return wire.Errorf(wire.ErrBadRequest, "%s: invalid group id", wire.MethodSessionSetGroups)
		case utf8.RuneCountInString(g.Name) > groupNameMax || control(g.Name):
			return wire.Errorf(wire.ErrBadRequest, "%s: invalid group name", wire.MethodSessionSetGroups)
		case len(g.Color) > groupColorMax || control(g.Color):
			return wire.Errorf(wire.ErrBadRequest, "%s: invalid group color", wire.MethodSessionSetGroups)
		case slices.ContainsFunc(groups[:i], func(o wire.SessionGroup) bool { return o.ID == g.ID }):
			return wire.Errorf(wire.ErrBadRequest, "%s: group %s is inside itself", wire.MethodSessionSetGroups, g.ID)
		}
	}
	return nil
}

// setGroups places the sessions of p, stopped ones too, and pushes those
// that changed. Nothing changes when one of them is invalid; sessions that
// are gone are passed over, as the others of the group still move.
func (d *Daemon) setGroups(p wire.SessionSetGroupsParams) error {
	for _, place := range p.Sessions {
		if place.ID == "" {
			return wire.Errorf(wire.ErrBadRequest, "%s: id is empty", wire.MethodSessionSetGroups)
		}
		if err := checkGroups(place.Groups); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	live := d.liveGroupsLocked()
	stored, stopped := false, false
	for _, place := range p.Sessions {
		// One that was lost is both: listed as ended, and stopped.
		s, old := d.sessions[place.ID], d.stoppedGroupsLocked(place.ID)
		var had *[]wire.SessionGroup
		if s != nil {
			had = s.s.Groups
		} else if old != nil {
			had = *old
		} else {
			continue
		}
		// An app that knows no colors sends none, and must not take them
		// away.
		groups := append([]wire.SessionGroup{}, place.Groups...)
		for i, g := range groups {
			if g.Color == "" {
				groups[i].Color = live[g.ID].Color
			}
			if groups[i].Color == "" && had != nil {
				if j := slices.IndexFunc(*had, func(o wire.SessionGroup) bool { return o.ID == g.ID }); j >= 0 {
					groups[i].Color = (*had)[j].Color
				}
			}
		}
		if had != nil && slices.Equal(*had, groups) {
			continue
		}
		if old != nil {
			*old = &groups
			stopped = true
		}
		if s == nil {
			continue
		}
		s.s.Groups = &groups
		if !s.ended {
			d.groups[place.ID] = groups
			stored = true
		}
		d.sessionChangedLocked(s)
	}
	if stored {
		d.saveNicknamesLocked()
	}
	if stopped {
		d.stoppedChangedLocked()
	}
	return nil
}

// liveGroupsLocked are the groups around the live sessions, by id, one with
// a color before one without.
func (d *Daemon) liveGroupsLocked() map[string]wire.SessionGroup {
	live := map[string]wire.SessionGroup{}
	for _, s := range d.sessions {
		if s.ended || s.s.Groups == nil {
			continue
		}
		for _, g := range *s.s.Groups {
			if g.Color != "" || live[g.ID].Color == "" {
				live[g.ID] = g
			}
		}
	}
	return live
}

// stoppedGroupsLocked is where the groups of stopped agent or shell id are
// kept (nil: there is none).
func (d *Daemon) stoppedGroupsLocked(id string) **[]wire.SessionGroup {
	if i := slices.IndexFunc(d.stopped, func(st wire.StoppedAgent) bool { return st.ID == id }); i >= 0 {
		return &d.stopped[i].Groups
	}
	if i := slices.IndexFunc(d.stoppedShells, func(st stoppedShell) bool { return st.ID == id }); i >= 0 {
		return &d.stoppedShells[i].Groups
	}
	return nil
}

// takeOverGroupsLocked puts s, which nobody placed yet, in the groups of
// the stopped agent or shell it continues, as the live sessions in them name
// and color them now.
func (d *Daemon) takeOverGroupsLocked(s *session, had []wire.SessionGroup) {
	live := d.liveGroupsLocked()
	groups := append([]wire.SessionGroup{}, had...)
	for i, g := range groups {
		if now, ok := live[g.ID]; ok {
			groups[i] = now
		}
	}
	s.s.Groups = &groups
	d.groups[s.s.ID] = groups
	d.saveNicknamesLocked()
}

// keptGroupsLocked are the groups kept for session id (nil: never placed).
func (d *Daemon) keptGroupsLocked(id string) *[]wire.SessionGroup {
	if groups, ok := d.groups[id]; ok {
		return &groups
	}
	return nil
}

// dropGroupsLocked forgets the groups of session id, which ended.
func (d *Daemon) dropGroupsLocked(id string) {
	if _, ok := d.groups[id]; ok {
		delete(d.groups, id)
		d.saveNicknamesLocked()
	}
}
