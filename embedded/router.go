package embedded

import (
	"context"
	"encoding/json"
	"sync"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/driverregistry"
)

// Router is the single unified entry point for product-side kernel routing:
// embedded (linked) → sidecar → in-tree, with negotiation as a gate and
// explicit, observable fallback. It is safe for concurrent use.
//
// Product code should construct one Router at startup and use:
//
//	drv, route, err := router.Open(ctx, spec, pool)
//	// pure capability calls:
//	out, err := router.Call(ctx, CapSQLRisk, jsonRequest)
//
// The same dbcore.Driver surface comes back from all three sources (rule 5:
// driver differences never leak); Route only carries diagnostic provenance.
type Router struct {
	policy Policy

	// fallback is the v4 router; always non-nil after normalise.
	fallback *driverregistry.Registry

	// handshake state (guarded by mu). Once a handshake succeeds its descriptor
	// is cached; once it fails with an ABI error the failure is terminal for
	// this Router — the L0 contract forbids silently downgrading a mismatch.
	mu            sync.Mutex
	handshake     *Descriptor
	handshakeErr  error
	handshakeDone chan struct{}
	// lastRoute records the latest decision for diagnostics/telemetry.
	lastRoute Route
}

// New returns a Router with the given policy. A nil Driver in policy installs
// a private driverregistry (no global state, no cross-layer import).
func New(policy Policy) *Router {
	fb := policy.Driver
	if fb == nil {
		fb = driverregistry.New()
	}
	// handshakeDone stays nil until the first Negotiate: a non-nil channel here
	// would make every caller take the "wait for the winner" branch and block
	// forever, since no goroutine would ever close it.
	return &Router{policy: policy, fallback: fb}
}

// DefaultPolicy is the shipped default: negotiation on, ABI v1, sidecar-first
// cost ordering among the v4 routes, strict capability revision. No library is
// injected, so a default Router honestly reports "unavailable" and routes
// through the v4 path until a product wires in its cgo/wasm library (#4).
func DefaultPolicy(library Library) Policy {
	return Policy{
		Negotiation: Negotiation{
			Enabled:                  true,
			HostABIVersion:           DefaultHostABIVersion,
			StrictCapabilityRevision: true,
			Fallback:                 FallbackSidecar,
		},
		Library: library,
	}
}

// Registry exposes the v4 router so products can register sidecar openers
// before calling Open. It is the same instance the fallback path uses.
func (r *Router) Registry() *driverregistry.Registry { return r.fallback }

// RegisterSidecar mirrors driverregistry.RegisterSidecar for the fallback path.
func (r *Router) RegisterSidecar(kind dscore.DatabaseKind, opener driverregistry.Opener) error {
	return r.fallback.RegisterSidecar(kind, opener)
}

// Negotiate performs the L0 handshake once and returns the descriptor. The
// result is cached; concurrent callers share one handshake. Errors are typed
// ABIErrorValue so callers can distinguish "disabled / no library" (fallback
// allowed) from an ABI mismatch (hard rejection, no silent downgrade).
func (r *Router) Negotiate(ctx context.Context) (Descriptor, error) {
	r.mu.Lock()
	done := r.handshakeDone
	first := false
	if done == nil {
		done = make(chan struct{})
		r.handshakeDone = done
		first = true
	}
	r.mu.Unlock()

	if !first {
		select {
		case <-done:
		case <-ctx.Done():
			return Descriptor{}, ctx.Err()
		}
		r.mu.Lock()
		d, err := r.handshake, r.handshakeErr
		r.mu.Unlock()
		if err != nil {
			return Descriptor{}, err
		}
		return *d, nil
	}

	// Do the slow handshake outside the lock; store the winner and wake waiters.
	d, err := r.handshakeLocked(ctx)
	r.mu.Lock()
	if err == nil {
		cp := d
		r.handshake = &cp
	} else {
		r.handshakeErr = err
	}
	close(done)
	r.mu.Unlock()
	return d, err
}

// handshakeLocked performs the negotiation decision (called once).
func (r *Router) handshakeLocked(ctx context.Context) (Descriptor, error) {
	if !r.policy.Negotiation.Enabled {
		return Descriptor{}, ErrEmbeddedDisabled
	}
	if r.policy.Library == nil {
		return Descriptor{}, ErrEmbeddedUnavailable
	}
	ver := r.policy.Negotiation.HostABIVersion
	if ver == 0 {
		ver = DefaultHostABIVersion
	}
	header := Header{
		ABIVersion:         ver,
		MinABIVersion:      ver, // host only accepts this major and above
		TargetTriple:       TargetCGO.String(),
		CapabilityRevision: ExpectedCapabilityRevision,
	}
	desc, err := r.policy.Library.Handshake(ctx, header)
	if err != nil {
		// Preserve a typed ABI code from the library; otherwise mark internal.
		var abi *ABIErrorValue
		if errorsAs(err, &abi) {
			return Descriptor{}, err
		}
		return Descriptor{}, &ABIErrorValue{Code: ErrInternal, Message: err.Error()}
	}
	if err := ValidateDescriptor(desc, ver, r.policy.Negotiation.StrictCapabilityRevision); err != nil {
		return Descriptor{}, err
	}
	return desc, nil
}

// errorsAs is a tiny indirection so this file does not import errors directly
// (the sentinel types live in negotiate.go, which does).
func errorsAs(err error, target **ABIErrorValue) bool {
	for err != nil {
		if e, ok := err.(*ABIErrorValue); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func (r *Router) library() Library { return r.policy.Library }

// descriptor returns the cached descriptor after a successful negotiation.
func (r *Router) descriptor() (Descriptor, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.handshake == nil {
		return Descriptor{}, false
	}
	return *r.handshake, true
}

func (r *Router) last() Route {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastRoute
}

func (r *Router) record(route Route) Route {
	r.mu.Lock()
	r.lastRoute = route
	r.mu.Unlock()
	return route
}

// Select decides the source for a kind WITHOUT opening a driver. Products can
// use it in startup health checks or to log the effective routing table.
//
// Order:
//  1. negotiation off / no library / handshake error that is a fallback reason
//     → v4 route (sidecar-first policy still respects in-tree factories);
//  2. ABI error (mismatch / unknown symbol / not pure) → hard error, no route;
//  3. handshake ok → embedded for pure capability calls; Open still resolves a
//     dbcore.Driver through the v4 route so session/execute semantics do not
//     change (only pure capability calls skip IPC).
func (r *Router) Select(ctx context.Context, kind dscore.DatabaseKind) (Route, error) {
	_, err := r.Negotiate(ctx)
	if err == nil {
		return r.record(Route{Source: driverregistry.Source("embedded"), Embedded: true,
			Reason: Reason{Message: "linked library handshake ok"}}), nil
	}
	if IsUnavailable(err) {
		src, reason := r.v4Source(kind, err)
		return r.record(Route{Source: src, Fallback: true, Reason: reason}), nil
	}
	return Route{}, err
}

// Open is the unified driver entry point. It always resolves through the v4
// router so session/execute/snapshot behaviour is byte-identical to pre-v5
// products; embedded embedding only redirects pure capability calls.
func (r *Router) Open(ctx context.Context, spec dscore.ConnSpec, pool dscore.PoolConfig) (dscore.Driver, Route, error) {
	if string(spec.Kind) == "" {
		return nil, Route{}, &dscore.Error{Code: dscore.ErrCodeNotSupported, Message: "embedded: empty kind"}
	}
	route, err := r.Select(ctx, spec.Kind)
	if err != nil {
		return nil, Route{}, err
	}
	drv, src, err := r.fallback.Resolve(ctx, spec, pool)
	if err != nil {
		return nil, Route{}, err
	}
	// If the v4 router served a different source than the route predicted,
	// report the real one (honest telemetry) while keeping Embedded=false.
	if src != route.Source && !route.Embedded {
		route.Source = src
	}
	return drv, route, nil
}

// v4Source implements the "fallback must still respect in-tree first" rule.
func (r *Router) v4Source(kind dscore.DatabaseKind, why error) (driverregistry.Source, Reason) {
	reason := Reason{Code: codeOf(why), Message: why.Error()}
	if dscore.HasFactory(kind) {
		return driverregistry.SourceInTree, reason
	}
	if r.policy.Negotiation.Fallback == FallbackSidecar && r.fallback.HasSidecar(kind) {
		return driverregistry.SourceSidecar, reason
	}
	return driverregistry.SourceInTree, reason
}

func codeOf(err error) ABIError {
	for err != nil {
		if e, ok := err.(*ABIErrorValue); ok {
			return e.Code
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return ErrUnspecified
}

// Call invokes one pure capability on the linked library. The JSON request and
// response bytes are the L0 wire shape; the adapter does not reinterpret them,
// which is what makes a field-by-field comparison with the in-process kernel
// meaningful. A route must have Embedded=true; otherwise the call is rejected
// with a typed ABI error so a product can apply its own v4 sidecar path rather
// than silently crossing a process boundary it did not expect.
func (r *Router) Call(ctx context.Context, capability string, request []byte) ([]byte, error) {
	// A successful negotiation *is* the embedded route for pure calls; Call does
	// not go through Select, so relying on lastRoute would wrongly reject every
	// first call. Descriptor presence is the authoritative signal here.
	if _, ok := r.descriptor(); !ok {
		if _, err := r.Negotiate(ctx); err != nil {
			return nil, err
		}
	}
	if !isPureCapability(capability) {
		return nil, &ABIErrorValue{Code: ErrCapabilityNotPure, Message: capability}
	}
	if r.policy.Library == nil {
		return nil, ErrEmbeddedUnavailable
	}
	return r.libraryCall(ctx, capability, request)
}

// CallJSON is the typed convenience form: it marshals req and unmarshals the
// library response into out. Both sides use encoding/json so field tags match
// the in-process kernel structs exactly (the parity test relies on this).
func (r *Router) CallJSON(ctx context.Context, capability string, req any, out any) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	resp, err := r.Call(ctx, capability, raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(resp, out)
}

func isPureCapability(name string) bool {
	switch name {
	case CapSQLFormat, CapSQLRisk, CapMasking, CapDataGen, CapSchemaDiff, CapFuzzy, CapKeyset:
		return true
	default:
		return false
	}
}
