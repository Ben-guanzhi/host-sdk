// Package driverregistry is the v4 #9 product-side router.
//
// Products resolve a DatabaseKind to a driver through this package instead of
// calling dbcore.Open directly. The DEFAULT path is always in-tree (the 12
// first-party drivers stay the stability base); a sidecar opener is opt-in and
// only consulted when the kernel has no in-tree factory. Products are unaware
// of where the driver runs — the same dbcore.Driver surface comes back either
// way (rule 5: driver differences never leak).
//
// Layer: L2 (host-sdk). The sidecar seam is an interface here, so host-sdk
// does NOT need to import plugin-runtime (also L2) and L1 never imports L2.
package driverregistry

import (
	"context"
	"fmt"
	"sort"
	"sync"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/session"
)

// Source records where a driver came from. Informational only; never a
// capability decision.
type Source string

const (
	SourceInTree  Source = "in-tree"
	SourceSidecar Source = "sidecar"
)

// Opener resolves a connection spec into a kernel driver. A product injects
// the sidecar opener (which may wrap plugin-runtime's driver Host); the
// in-tree opener defaults to dbcore.Open.
type Opener func(ctx context.Context, spec dscore.ConnSpec, pool dscore.PoolConfig) (dscore.Driver, error)

// Registry routes kinds to drivers. It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	sidecars map[session.Kind]Opener
	inTree   Opener
}

// New returns a registry that routes everything through dbcore.Open.
func New() *Registry {
	return &Registry{sidecars: map[session.Kind]Opener{}, inTree: dscore.Open}
}

// RegisterSidecar installs a sidecar opener for kind. It never replaces an
// in-tree path (first-party drivers stay in-tree by design).
func (r *Registry) RegisterSidecar(kind session.Kind, opener Opener) error {
	if opener == nil {
		return &dscore.Error{Code: "ERR_INVALID_ARGUMENT", Message: "driverregistry: nil opener"}
	}
	// Manifest shadowing protection: a sidecar must not claim an in-tree kind.
	// Otherwise a plugin declaring "kind": "mysql" would shadow the built-in MySQL
	// driver and receive credentials resolved for that connection (Tabularis bug).
	if dscore.HasFactory(kind) {
		return &dscore.Error{Code: "ERR_INVALID_ARGUMENT", Message: "driverregistry: sidecar cannot shadow in-tree kind " + string(kind)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.sidecars[kind]; dup {
		return &dscore.Error{Code: "ERR_INVALID_ARGUMENT", Message: "driverregistry: sidecar already registered for " + string(kind)}
	}
	r.sidecars[kind] = opener
	return nil
}

// HasSidecar reports whether kind has a sidecar opener.
func (r *Registry) HasSidecar(kind session.Kind) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.sidecars[kind]
	return ok
}

// Resolve opens a driver for spec, reporting which source served it.
//
// The kernel ConnSpec is passed through verbatim: DSN parsing is engine-
// specific and stays in the product / kernel, never in this neutral router.
// session.Kind is an alias of dscore.DatabaseKind, so callers can use either
// vocabulary without translation.
func (r *Registry) Resolve(ctx context.Context, spec dscore.ConnSpec, pool dscore.PoolConfig) (dscore.Driver, Source, error) {
	if string(spec.Kind) == "" {
		return nil, "", &dscore.Error{Code: dscore.ErrCodeNotSupported, Message: "driverregistry: empty kind"}
	}
	if dscore.HasFactory(spec.Kind) {
		drv, err := r.inTree(ctx, spec, pool)
		if err != nil {
			return nil, "", err
		}
		return drv, SourceInTree, nil
	}
	r.mu.RLock()
	opener, ok := r.sidecars[session.Kind(spec.Kind)]
	r.mu.RUnlock()
	if !ok {
		return nil, "", &dscore.Error{Code: dscore.ErrCodeNotSupported,
			Message: fmt.Sprintf("driverregistry: no in-tree factory or sidecar for %q", spec.Kind)}
	}
	drv, err := opener(ctx, spec, pool)
	if err != nil {
		return nil, "", err
	}
	return drv, SourceSidecar, nil
}

// RegisteredSidecars lists kinds with a sidecar opener, sorted.
func (r *Registry) RegisteredSidecars() []session.Kind {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]session.Kind, 0, len(r.sidecars))
	for k := range r.sidecars {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
