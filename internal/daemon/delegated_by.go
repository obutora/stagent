package daemon

import "github.com/obutora/stagent/internal/wire"

// delegatedBy is the parent that request r names for its child.
func delegatedBy(r *delegationRec) *wire.DelegatedBy {
	return &wire.DelegatedBy{DelegationID: r.ID, ConversationRef: r.Parent.ConversationRef}
}

// delegatedByLocked is the parent of session sessionID when a delegation
// started it (in any state: a holder registering again after a daemon
// restart keeps it), nil otherwise.
func (d *Daemon) delegatedByLocked(sessionID string) *wire.DelegatedBy {
	for _, r := range d.delegations {
		if r.Child.SessionID == sessionID {
			return delegatedBy(r)
		}
	}
	return nil
}
