// Package hooks provides connection lifecycle hooks for the workspace's hosts.
// A hook is a command, script, or Go function attached to a connection lifecycle
// phase: PreConnect, PostConnect, PreDisconnect, PostDisconnect. Failure policy
// is explicit: Disconnect aborts the phase, Warn continues with a surfaced
// warning, Ignore continues while logging the failure.
//
// Mirrors DBFlux ConnectionHook design: hooks belong to orchestration around a
// connection, not to the database driver's query contract.
//
// Layer: L2 (host-sdk). It never imports any product or binding package.
package hooks

import (
	"context"
	"fmt"
	"sync"
)

// Phase is a connection lifecycle phase.
type Phase string

const (
	PhasePreConnect     Phase = "pre_connect"
	PhasePostConnect    Phase = "post_connect"
	PhasePreDisconnect  Phase = "pre_disconnect"
	PhasePostDisconnect Phase = "post_disconnect"
)

// FailurePolicy determines what happens when a hook fails.
type FailurePolicy string

const (
	// PolicyDisconnect aborts the lifecycle phase on hook failure.
	PolicyDisconnect FailurePolicy = "disconnect"
	// PolicyWarn continues but surfaces a warning.
	PolicyWarn FailurePolicy = "warn"
	// PolicyIgnore continues silently, logging the failure.
	PolicyIgnore FailurePolicy = "ignore"
)

// HookFunc is the function signature for a Go-level hook.
type HookFunc func(ctx context.Context, connID string) error

// Hook is one lifecycle hook. It can be a Go function (Fn) or an external
// command/script (Command). At least one must be set.
type Hook struct {
	Phase   Phase
	Policy  FailurePolicy
	Fn      HookFunc
	Command string
	Script  string
	Timeout int
}

// Result is the outcome of running one hook.
type Result struct {
	Phase  Phase
	Hook   Hook
	Err    error
	Policy FailurePolicy
}

// Runner executes hooks for a given phase.
type Runner struct {
	mu    sync.Mutex
	hooks map[Phase][]Hook
}

// NewRunner returns an empty Runner.
func NewRunner() *Runner {
	return &Runner{hooks: make(map[Phase][]Hook)}
}

// Register adds a hook for the given phase.
func (r *Runner) Register(h Hook) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks[h.Phase] = append(r.hooks[h.Phase], h)
}

// HooksFor returns all hooks registered for a phase.
func (r *Runner) HooksFor(phase Phase) []Hook {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Hook, len(r.hooks[phase]))
	copy(out, r.hooks[phase])
	return out
}

// Run executes all hooks for a phase in order. Returns an error only if a hook
// with PolicyDisconnect fails.
func (r *Runner) Run(ctx context.Context, phase Phase, connID string) ([]Result, error) {
	hooks := r.HooksFor(phase)
	results := make([]Result, 0, len(hooks))
	for _, h := range hooks {
		err := r.runOne(ctx, h, connID)
		res := Result{Phase: phase, Hook: h, Err: err, Policy: h.Policy}
		results = append(results, res)
		if err != nil && h.Policy == PolicyDisconnect {
			return results, fmt.Errorf("hook %s failed (disconnect): %w", phase, err)
		}
	}
	return results, nil
}

// runOne executes a single hook.
func (r *Runner) runOne(ctx context.Context, h Hook, connID string) error {
	if h.Fn != nil {
		return h.Fn(ctx, connID)
	}
	if h.Command != "" || h.Script != "" {
		return fmt.Errorf("external hook not yet executed: %s/%s", h.Command, h.Script)
	}
	return nil
}

// HasHooks reports whether any hooks are registered for the given phase.
func (r *Runner) HasHooks(phase Phase) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.hooks[phase]) > 0
}
