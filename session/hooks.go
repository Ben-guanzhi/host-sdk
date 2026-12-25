package session

import (
	"context"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/hooks"
)

// HookedManager wraps a Manager with connection lifecycle hooks.
//
// The hook phases mirror DBFlux's ConnectionHook: PreConnect before the dial,
// PostConnect after it succeeds, PreDisconnect before close, PostDisconnect
// after close. A hook with PolicyDisconnect aborts the operation and its error
// is returned to the caller.
//
// The decorator is transparent when no hooks are registered: every method
// delegates to the wrapped manager unchanged.
type HookedManager struct {
	inner Manager
	hooks *hooks.Runner
}

// NewHookedManager returns a Manager that runs lifecycle hooks around inner.
func NewHookedManager(inner Manager, runner *hooks.Runner) *HookedManager {
	return &HookedManager{inner: inner, hooks: runner}
}

// Open runs PreConnect, opens the session, then runs PostConnect. A PreConnect
// hook with PolicyDisconnect failing aborts the open before any connection is
// made; a PostConnect hook failing the same way closes the session it just
// opened so a failed lifecycle never leaks a connection.
func (m *HookedManager) Open(ctx context.Context, spec ConnectionSpec, database, schema string) (Handle, error) {
	if m.hooks != nil {
		if _, err := m.hooks.Run(ctx, hooks.PhasePreConnect, spec.ID); err != nil {
			return Handle{}, err
		}
	}
	h, err := m.inner.Open(ctx, spec, database, schema)
	if err != nil {
		return Handle{}, err
	}
	if m.hooks != nil {
		if _, err := m.hooks.Run(ctx, hooks.PhasePostConnect, spec.ID); err != nil {
			// Roll back the connection we just opened so a rejected
			// PostConnect hook does not leave a live session behind.
			_ = m.inner.Close(ctx, h.ID)
			return Handle{}, err
		}
	}
	return h, nil
}

// Close runs PreDisconnect, closes the session, then runs PostDisconnect. A
// PreDisconnect failure with PolicyDisconnect aborts the close (the session
// stays open); PostDisconnect runs only after the session is actually closed.
func (m *HookedManager) Close(ctx context.Context, sessionID string) error {
	if m.hooks != nil {
		if _, err := m.hooks.Run(ctx, hooks.PhasePreDisconnect, sessionID); err != nil {
			return err
		}
	}
	err := m.inner.Close(ctx, sessionID)
	if err != nil {
		return err
	}
	if m.hooks != nil {
		_, _ = m.hooks.Run(ctx, hooks.PhasePostDisconnect, sessionID)
	}
	return nil
}

// Connection delegates to the wrapped manager. Hooks do not apply to lookups.
func (m *HookedManager) Connection(ctx context.Context, sessionID string) (dscore.Connection, error) {
	return m.inner.Connection(ctx, sessionID)
}

// Compile-time assertion that HookedManager satisfies Manager.
var _ Manager = (*HookedManager)(nil)
