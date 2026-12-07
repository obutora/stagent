package transcript

// lastToolRows is how many of the newest rows LastTool looks through: a
// call is followed by its output (never a row) and seldom by more than a
// few rows of the assistant's text.
const lastToolRows = 16

// LastTool is the newest tool call among the last rows of harness's
// transcript at path that came at since (unix ms) or later, as one line:
// the tool and its summary ("Edit src/Pricing.svelte"; Session.last_tool).
// A row whose time the harness does not record counts as later. "" when
// none of those rows is such a call; a question to the user is no call
// here.
func LastTool(path, harness string, since int64) (string, error) {
	p, err := ReadPage(path, harness, 0, lastToolRows)
	if err != nil {
		return "", err
	}
	for i := len(p.Messages) - 1; i >= 0; i-- {
		m := p.Messages[i]
		if m.Time != 0 && m.Time < since {
			break
		}
		if m.Role == RoleTool && m.Ask == nil {
			return lastLine(m), nil
		}
	}
	return "", nil
}
