package extension

import "errors"

// ErrInvalidTransition is returned when an event is not defined for the
// component's current state. The state is left unchanged.
var ErrInvalidTransition = errors.New("extension: invalid lifecycle transition")

// State is a point in the component lifecycle (ADR-001 §4.4).
type State int32

const (
	// Absent means the component is not installed.
	Absent State = iota
	// Installed means the component is registered but not running.
	Installed
	// Enabled means the component's entrypoints are attached.
	Enabled
	// Disabled means the component is installed but switched off by the user.
	Disabled
)

var stateNames = [...]string{"absent", "installed", "enabled", "disabled"}

func (s State) String() string {
	if s < 0 || int(s) >= len(stateNames) {
		return "unknown"
	}
	return stateNames[s]
}

// Event is a lifecycle operation requested on a component.
type Event int32

const (
	// Install registers a component. Only valid from Absent.
	Install Event = iota
	// Enable attaches the component's entrypoints.
	Enable
	// Disable detaches the component's entrypoints without uninstalling it.
	Disable
	// Uninstall removes the component. Allowed from every installed state,
	// because uninstalling implies disabling.
	Uninstall
	// Rollback undoes the most recent forward step: Enabled → Installed and
	// Installed → Absent. A disabled component is rolled back by Uninstall.
	Rollback
)

// transitions is the complete transition table. An (state, event) pair that is
// absent here is illegal and rejected by Next.
var transitions = map[State]map[Event]State{
	Absent: {
		Install: Installed,
	},
	Installed: {
		Enable:    Enabled,
		Uninstall: Absent,
		Rollback:  Absent,
	},
	Enabled: {
		Disable:   Disabled,
		Uninstall: Absent,
		Rollback:  Installed,
	},
	Disabled: {
		Enable:    Enabled,
		Uninstall: Absent,
	},
}

// CanTransition reports whether ev is legal from s.
func CanTransition(s State, ev Event) bool {
	_, ok := transitions[s][ev]
	return ok
}

// Next returns the state after ev is applied to s, or ErrInvalidTransition.
func Next(s State, ev Event) (State, error) {
	next, ok := transitions[s][ev]
	if !ok {
		return s, ErrInvalidTransition
	}
	return next, nil
}
