package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Errors of the lifecycle manager. Each maps to a PROTOCOL-v3 error code via
// ErrorCode.
var (
	ErrNotFound           = errors.New("extension: component not found")
	ErrBusy               = errors.New("extension: component is transitioning")
	ErrActiveConnections  = errors.New("extension: component has active connections")
	ErrInUse              = errors.New("extension: component is still referenced")
	ErrHardDependency     = errors.New("extension: only soft dependencies are allowed")
	ErrDependencyCycle    = errors.New("extension: dependency cycle")
	ErrUnsupportedRuntime = errors.New("extension: runtime is not supported by this host")
	ErrNotEnabled         = errors.New("extension: component is not enabled")
	ErrNoID               = errors.New("extension: component id is empty")
	// ErrHostIncompatible means the component's manifest spec.host window does
	// not cover this host's version. Rejected at install time.
	ErrHostIncompatible = errors.New("extension: host version is outside the component's window")
)

// RuntimeWasm is the reserved runtime value of the manifest contract. No WASM
// plugin host is built (workspace-spec v5 #9, reaffirmed 2026-12-05), so the
// manager refuses it at install time.
const RuntimeWasm = "wasm"

// Dependency is one entry of the manifest's soft-dependency list.
type Dependency struct {
	ID       string `json:"id"`
	Version  string `json:"version,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// InstallOptions is what the host hands the manager after it has loaded and
// validated a manifest. Manifest itself is stored opaquely.
type InstallOptions struct {
	ID                         string
	Version                    string
	Runtime                    string
	Permissions                []string
	Requires                   []Dependency
	RequiresNoActiveConnection bool
	Manifest                   json.RawMessage
	// HostWindow is the manifest's spec.host comparator list (e.g.
	// ">=3.2.0 <5.0.0"). Empty skips the host-version check.
	HostWindow string
}

// Snapshot is a read-only view of a registered component.
type Snapshot struct {
	Record
	// Unsatisfied lists the soft dependencies that are declared but not installed.
	Unsatisfied []string
	// References is the number of in-flight host calls holding the component.
	References int
}

// Hooks are the host's side of the lifecycle. Enable and Disable attach and
// detach entrypoints; Export hands user data to the host catalog and returns a
// reference to it (ADR-001 R10); ActiveConnections reports how many open
// connections depend on the component. A nil hook is treated as a no-op.
type Hooks struct {
	Enable            func(ctx context.Context, id string) error
	Disable           func(ctx context.Context, id string) error
	Export            func(ctx context.Context, id string) (ref string, err error)
	ActiveConnections func(id string) int
}

type entry struct {
	Record
	unsatisfied []string // soft dependencies missing at install time
	refs        int
	busy        bool
}

// Manager owns the component registry and serializes lifecycle transitions.
// Create it with NewManager; the zero value is not usable.
type Manager struct {
	mu      sync.Mutex
	entries map[string]*entry
	store   Store
	broker  *Broker
	hooks   Hooks
	// hostVersion is this host's identity, semver-prefixed. Empty disables
	// host-window validation at install.
	hostVersion string
}

// ManagerOption configures optional host identity on a Manager.
type ManagerOption func(*Manager)

// WithHostVersion tells the manager which host version to compare against each
// component's manifest spec.host window at install time. An empty or non-semver
// value (e.g. "dev" in local builds) disables the comparison rather than
// refusing every component.
func WithHostVersion(v string) ManagerOption {
	return func(m *Manager) { m.hostVersion = strings.TrimSpace(v) }
}

// NewManager returns a manager backed by store. A nil broker is replaced by an
// empty one, so permissions still deny by default.
func NewManager(store Store, broker *Broker, hooks Hooks, opts ...ManagerOption) *Manager {
	if broker == nil {
		broker = NewBroker(BrokerOptions{})
	}
	m := &Manager{entries: make(map[string]*entry), store: store, broker: broker, hooks: hooks}
	for _, o := range opts {
		o(m)
	}
	return m
}

// ErrorCode maps an error returned by this package to its PROTOCOL-v3 code.
// Lifecycle rejections (invalid transition, not enabled) are host-side only
// and use ERR_INVALID_STATE.
func ErrorCode(err error) string {
	var merr *ManifestError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotPermitted):
		return "ERR_NOT_PERMITTED"
	case errors.As(err, &merr), errors.Is(err, ErrInvalidManifest):
		// PROTOCOL-v3 §1: a manifest that fails schema validation or names a
		// refused runtime is ERR_MANIFEST_INVALID, never ERR_INTERNAL.
		return "ERR_MANIFEST_INVALID"
	case errors.Is(err, ErrBusy), errors.Is(err, ErrActiveConnections), errors.Is(err, ErrInUse):
		return "ERR_BUSY"
	case errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrNotEnabled):
		return "ERR_INVALID_STATE"
	case errors.Is(err, ErrNoID):
		return "ERR_MANIFEST_INVALID"
	case errors.Is(err, ErrHardDependency), errors.Is(err, ErrDependencyCycle):
		return "ERR_DEPENDENCY_CYCLE"
	case errors.Is(err, ErrUnsupportedRuntime), errors.Is(err, ErrBadVersion):
		return "ERR_HOST_INCOMPATIBLE"
	case errors.Is(err, ErrNotFound):
		return "ERR_NOT_SUPPORTED"
	case errors.Is(err, ErrHostIncompatible):
		return "ERR_HOST_INCOMPATIBLE"
	default:
		return "ERR_INTERNAL"
	}
}

// Install registers a component in the Installed state. It returns the soft
// dependencies that are declared but not installed; the caller degrades the
// entrypoints that need them (PROTOCOL-v3 §1.1) instead of failing the install.
func (m *Manager) Install(ctx context.Context, opts InstallOptions) ([]string, error) {
	if opts.ID == "" {
		return nil, ErrNoID
	}
	if opts.Runtime == RuntimeWasm {
		return nil, fmt.Errorf("%w: %s is a reserved value", ErrUnsupportedRuntime, RuntimeWasm)
	}
	if err := m.checkHostWindow(opts.HostWindow); err != nil {
		return nil, err
	}
	for _, d := range opts.Requires {
		if !d.Optional {
			return nil, fmt.Errorf("%w: %s requires %s", ErrHardDependency, opts.ID, d.ID)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.entries[opts.ID]; ok && cur.busy {
		return nil, ErrBusy
	}
	if _, err := Next(m.stateOf(opts.ID), Install); err != nil {
		return nil, fmt.Errorf("%w: install %s from %s", err, opts.ID, m.stateOf(opts.ID))
	}
	if err := m.detectCycleLocked(opts.ID, opts.Requires); err != nil {
		return nil, err
	}

	e := &entry{Record: Record{
		ID:                         opts.ID,
		Version:                    opts.Version,
		Runtime:                    opts.Runtime,
		Permissions:                append([]string(nil), opts.Permissions...),
		Requires:                   append([]Dependency(nil), opts.Requires...),
		RequiresNoActiveConnection: opts.RequiresNoActiveConnection,
		Manifest:                   append(json.RawMessage(nil), opts.Manifest...),
		State:                      Installed,
	}}
	m.entries[opts.ID] = e
	m.refreshDependenciesLocked()
	m.broker.Declare(opts.ID, opts.Permissions)
	if err := m.persistLocked(ctx); err != nil {
		delete(m.entries, opts.ID)
		m.refreshDependenciesLocked()
		m.broker.Revoke(opts.ID)
		return nil, err
	}
	return append([]string(nil), e.unsatisfied...), nil
}

// checkHostWindow compares the component's spec.host window against the host
// version. With no host identity (empty or non-semver, e.g. "dev") there is
// nothing to compare against, so the check passes: an honest local build does
// not refuse every component. A malformed window is a manifest failure
// (ERR_MANIFEST_INVALID); a well-formed window that excludes the host is
// ERR_HOST_INCOMPATIBLE.
func (m *Manager) checkHostWindow(window string) error {
	if window == "" || m.hostVersion == "" {
		return nil
	}
	if _, err := parseVersion(m.hostVersion); err != nil {
		return nil
	}
	ok, err := SatisfiesHost(m.hostVersion, window)
	if err != nil {
		return fmt.Errorf("%w: host window %q: %v", ErrInvalidManifest, window, err)
	}
	if !ok {
		return fmt.Errorf("%w: host %s does not satisfy %q", ErrHostIncompatible, m.hostVersion, window)
	}
	return nil
}

// refreshDependenciesLocked recomputes which soft dependencies of every
// registered component are missing. It runs after every registry change, so a
// component installed before its dependency stops being degraded once the
// dependency arrives.
func (m *Manager) refreshDependenciesLocked() {
	for _, e := range m.entries {
		e.unsatisfied = e.unsatisfied[:0]
		for _, d := range e.Requires {
			if _, ok := m.entries[d.ID]; !ok {
				e.unsatisfied = append(e.unsatisfied, d.ID)
			}
		}
	}
}

// Enable attaches the component's entrypoints. A component whose soft
// dependencies are missing is still enabled; the caller decides which
// entrypoints to attach.
func (m *Manager) Enable(ctx context.Context, id string) error {
	return m.transition(ctx, id, Enable, func() error {
		if m.hooks.Enable != nil {
			return m.hooks.Enable(ctx, id)
		}
		return nil
	})
}

// Disable detaches the component's entrypoints. In-flight calls may continue
// until released; the component stays referenced until then.
func (m *Manager) Disable(ctx context.Context, id string) error {
	return m.transition(ctx, id, Disable, func() error {
		if m.hooks.Disable != nil {
			return m.hooks.Disable(ctx, id)
		}
		return nil
	})
}

func (m *Manager) transition(ctx context.Context, id string, ev Event, hook func() error) error {
	m.mu.Lock()
	e, next, err := m.beginLocked(id, ev)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	e.busy = true
	// The target state is visible while the hook runs (the entry is busy, so no
	// other transition can start): an Enable hook that attaches entrypoints
	// must see the component as Enabled. A failing hook restores the old state.
	from := e.State
	e.State = next
	m.mu.Unlock()

	// The host hook runs without the lock: it may call back into the manager.
	hookErr := hook()

	m.mu.Lock()
	defer m.mu.Unlock()
	e.busy = false
	if hookErr != nil {
		e.State = from
		return hookErr
	}
	return m.persistLocked(ctx)
}

// beginLocked looks the component up and validates the transition. On success
// it returns the entry and the target state; the caller marks it busy.
func (m *Manager) beginLocked(id string, ev Event) (*entry, State, error) {
	e, ok := m.entries[id]
	if !ok {
		return nil, Absent, ErrNotFound
	}
	if e.busy {
		return nil, e.State, ErrBusy
	}
	next, err := Next(e.State, ev)
	if err != nil {
		return nil, e.State, fmt.Errorf("%w: %s %s from %s", err, eventName(ev), id, e.State)
	}
	return e, next, nil
}

var eventNames = [...]string{"install", "enable", "disable", "uninstall", "rollback"}

func eventName(ev Event) string {
	if ev < 0 || int(ev) >= len(eventNames) {
		return "operate on"
	}
	return eventNames[ev]
}

// Uninstall removes a component in three steps (ADR-001 R10 / PROTOCOL-v3 §3):
// stop references, export user data, clear the registration. When export is
// true the host's Export hook is called and the returned reference is handed
// back to the caller. On failure the component stays registered; if it was
// enabled it is left Disabled, since its entrypoints have already been
// detached.
//
// RequiresNoActiveConnection is enforced: with open connections the uninstall
// is refused before anything is detached and the state is unchanged.
func (m *Manager) Uninstall(ctx context.Context, id string, export bool) (string, error) {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return "", ErrNotFound
	}
	if e.busy {
		m.mu.Unlock()
		return "", ErrBusy
	}
	if _, err := Next(e.State, Uninstall); err != nil {
		m.mu.Unlock()
		return "", fmt.Errorf("%w: uninstall %s from %s", err, id, e.State)
	}
	if e.RequiresNoActiveConnection && m.hooks.ActiveConnections != nil && m.hooks.ActiveConnections(id) > 0 {
		m.mu.Unlock()
		return "", fmt.Errorf("%w: %s", ErrActiveConnections, id)
	}
	e.busy = true
	wasEnabled := e.State == Enabled
	m.mu.Unlock()

	ref, err := m.uninstallSteps(ctx, e, wasEnabled, export)

	m.mu.Lock()
	e.busy = false
	if err == nil {
		delete(m.entries, id)
		m.refreshDependenciesLocked()
		m.broker.Revoke(id)
		if perr := m.persistLocked(ctx); perr != nil {
			err = perr
		}
	}
	m.mu.Unlock()
	return ref, err
}

// uninstallSteps runs with the entry marked busy and no lock held.
func (m *Manager) uninstallSteps(ctx context.Context, e *entry, wasEnabled, export bool) (string, error) {
	// 1. Stop references: detach entrypoints, then wait for in-flight calls.
	if wasEnabled && m.hooks.Disable != nil {
		if err := m.hooks.Disable(ctx, e.ID); err != nil {
			return "", err
		}
	}
	m.mu.Lock()
	refs := e.refs
	e.State = Disabled
	m.mu.Unlock()
	if refs > 0 {
		return "", fmt.Errorf("%w: %s has %d in-flight call(s)", ErrInUse, e.ID, refs)
	}
	// 2. Export user data before the registration is dropped, so a failed export
	//    never loses data (R10).
	if export && m.hooks.Export != nil {
		ref, err := m.hooks.Export(ctx, e.ID)
		if err != nil {
			return "", err
		}
		return ref, nil
	}
	// 3. Clearing the registration happens in Uninstall once this returns nil.
	return "", nil
}

// Rollback undoes the last forward step: an enabled component goes back to
// Installed, an installed one is uninstalled with data export.
func (m *Manager) Rollback(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return "", ErrNotFound
	}
	state := e.State
	next, err := Next(state, Rollback)
	m.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("%w: rollback %s from %s", err, id, state)
	}
	if next == Installed {
		// Undo of Enable: back to Installed (not Disabled), entrypoints detached.
		return "", m.transition(ctx, id, Rollback, func() error {
			if m.hooks.Disable != nil {
				return m.hooks.Disable(ctx, id)
			}
			return nil
		})
	}
	return m.Uninstall(ctx, id, true)
}

// Acquire marks the start of a host call into the component and returns a
// release function. A component with unreleased acquisitions cannot be
// uninstalled.
func (m *Manager) Acquire(id string) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return nil, ErrNotFound
	}
	if e.State != Enabled {
		return nil, fmt.Errorf("%w: %s is %s", ErrNotEnabled, id, e.State)
	}
	e.refs++
	var once sync.Once
	return func() { once.Do(func() { m.release(id) }) }, nil
}

func (m *Manager) release(id string) {
	m.mu.Lock()
	if e, ok := m.entries[id]; ok && e.refs > 0 {
		e.refs--
	}
	m.mu.Unlock()
}

// Get returns a snapshot of one component.
func (m *Manager) Get(id string) (Snapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Snapshot{}, false
	}
	return m.snapshotLocked(e), true
}

// List returns every registered component ordered by id.
func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, m.snapshotLocked(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) snapshotLocked(e *entry) Snapshot {
	s := Snapshot{
		Record:      e.Record,
		Unsatisfied: append([]string(nil), e.unsatisfied...),
		References:  e.refs,
	}
	return s
}

// Restore loads the persisted registry into memory. Every component comes
// back Installed first, so soft dependencies resolve in any file order; then
// the saved state is applied. Components that were enabled are re-enabled
// through the host hook; if the hook fails they come back Disabled rather
// than leaving the registry and the host out of step.
func (m *Manager) Restore(ctx context.Context) error {
	records, err := m.store.Load(ctx)
	if err != nil {
		return err
	}
	for _, r := range records {
		if _, err := m.Install(ctx, InstallOptions{
			ID: r.ID, Version: r.Version, Runtime: r.Runtime, Permissions: r.Permissions,
			Requires: r.Requires, RequiresNoActiveConnection: r.RequiresNoActiveConnection, Manifest: r.Manifest,
		}); err != nil {
			return fmt.Errorf("restore %s: %w", r.ID, err)
		}
	}
	for _, r := range records {
		switch r.State {
		case Enabled:
			if err := m.Enable(ctx, r.ID); err != nil {
				if err := m.forceState(ctx, r.ID, Disabled); err != nil {
					return err
				}
			}
		case Disabled:
			if err := m.forceState(ctx, r.ID, Disabled); err != nil {
				return err
			}
		}
	}
	return nil
}

// forceState sets a restored component's state without running hooks.
func (m *Manager) forceState(ctx context.Context, id string, s State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[id]; ok {
		e.State = s
	}
	return m.persistLocked(ctx)
}

// MarkDisabled brings an installed component up as Disabled without running
// the hooks: nothing was ever attached, so there is nothing to detach. It is
// for restoring a saved choice at startup; at runtime use Disable.
func (m *Manager) MarkDisabled(ctx context.Context, id string) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	if e.busy {
		m.mu.Unlock()
		return ErrBusy
	}
	if e.State != Installed {
		state := e.State
		m.mu.Unlock()
		return fmt.Errorf("%w: mark %s disabled from %s", ErrInvalidTransition, id, state)
	}
	e.State = Disabled
	defer m.mu.Unlock()
	return m.persistLocked(ctx)
}

// Permission routes a component's permission request through the broker.
func (m *Manager) Permission(component, permission string) error {
	return m.broker.Require(component, permission)
}

func (m *Manager) stateOf(id string) State {
	if e, ok := m.entries[id]; ok {
		return e.State
	}
	return Absent
}

// detectCycleLocked reports whether adding requires to id closes a cycle in
// the dependency graph of registered components.
func (m *Manager) detectCycleLocked(id string, requires []Dependency) error {
	var visit func(string, []string) error
	visit = func(node string, path []string) error {
		e, ok := m.entries[node]
		if !ok {
			return nil
		}
		for _, d := range e.Requires {
			if d.ID == id {
				return fmt.Errorf("%w: %s", ErrDependencyCycle, joinPath(append(path, d.ID)))
			}
			if err := visit(d.ID, append(path, d.ID)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, d := range requires {
		if d.ID == id {
			return fmt.Errorf("%w: %s requires itself", ErrDependencyCycle, id)
		}
		if err := visit(d.ID, []string{id, d.ID}); err != nil {
			return err
		}
	}
	return nil
}

func joinPath(p []string) string {
	out := ""
	for i, s := range p {
		if i > 0 {
			out += " → "
		}
		out += s
	}
	return out
}

func (m *Manager) persistLocked(ctx context.Context) error {
	if m.store == nil {
		return nil
	}
	records := make([]Record, 0, len(m.entries))
	for _, e := range m.entries {
		records = append(records, e.Record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return m.store.Save(ctx, records)
}
