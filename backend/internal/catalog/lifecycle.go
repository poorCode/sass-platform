package catalog

import "time"

// Model lifecycle helpers shared by the ops API and the gateway
// (docs/data/model-catalog.md §5, docs/architecture/ops-console.md §4.5,
// T-CAT-03).

// ValidStatus reports whether s is one of the four model statuses.
func ValidStatus(s string) bool { return validStatuses[s] }

// transitions is the model lifecycle state machine: active ↔ disabled,
// active → deprecated, deprecated → active|retired, retired is terminal.
// Remaining in the same status is not a transition.
var transitions = map[string]map[string]bool{
	"active":     {"disabled": true, "deprecated": true},
	"disabled":   {"active": true},
	"deprecated": {"active": true, "retired": true},
	"retired":    {},
}

// AllowedTransition reports whether moving a model from status from to status
// to is permitted by the lifecycle state machine.
func AllowedTransition(from, to string) bool { return transitions[from][to] }

// RetireAllowed reports whether a deprecated model may move to retired at now:
// now - deprecated_at must be at least noticeDays days. A model that was never
// deprecated (nil deprecated_at) may not be retired.
func RetireAllowed(deprecatedAt *time.Time, now time.Time, noticeDays int) bool {
	if deprecatedAt == nil {
		return false
	}
	if noticeDays < 0 {
		noticeDays = 0
	}
	return !now.Before(deprecatedAt.Add(time.Duration(noticeDays) * 24 * time.Hour))
}
