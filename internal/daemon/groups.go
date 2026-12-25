package daemon

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/obutora/stagent/internal/wire"
)

// The groups (グループ) the user puts sessions into in the desktop app's
// list. Each session carries the groups around it, outermost first
// (Session.Groups, set with session.set_groups), so that every desktop shows
// the same groups; a group whose sessions run on several hosts has one id on
// all of them, and no host learns of the others. The daemon only keeps and
// passes them on, in nicknames.json like the nicknames: across its restarts
// while the session lives, dropped when it ends.
//
// A session nobody placed (nil) differs from one the user took out of its
// groups (empty): a desktop gives the first the group it has for it, and
// takes the second out of its own.

const (
	// groupDepthMax is how many groups may be around a session.
	groupDepthMax = 16
	// groupIDMax and groupNameMax bound a group's id (bytes) and name
	// (code points).
	groupIDMax   = 64
	groupNameMax = 100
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
		case slices.ContainsFunc(groups[:i], func(o wire.SessionGroup) bool { return o.ID == g.ID }):
			return wire.Errorf(wire.ErrBadRequest, "%s: group %s is inside itself", wire.MethodSessionSetGroups, g.ID)
		}
	}
	return nil
}

// setGroups places the sessions of p and pushes those that changed. Nothing
// changes when one of them is invalid; sessions not listed any more are
// passed over, as the others of the group still move.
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
	stored := false
	for _, place := range p.Sessions {
		s := d.sessions[place.ID]
		if s == nil || s.s.Groups != nil && slices.Equal(*s.s.Groups, place.Groups) {
			continue
		}
		groups := slices.Clone(place.Groups)
		if groups == nil {
			groups = []wire.SessionGroup{}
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
	return nil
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
