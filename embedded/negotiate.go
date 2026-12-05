// Package embedded is the L2 host-sdk adapter for the "linked kernel" shape
// introduced by v5 #8. It gives Go products one neutral entry point for three
// kernel sources:
//
//   - in-tree:    dbcore linked as a normal Go library (the v1–v4 baseline);
//   - sidecar:    v4 capability sidecar / driver registry (out of process);
//   - embedded:   the v5 cgo/c-archive (or wasm) export surface, linked into
//     this process so pure capability calls cross no IPC boundary.
//
// The adapter is deliberately a *contract seam*, not a cgo shim: the cgo build
// surface is v5 #4 and is landed separately (and is not allowed to change the
// kernel's capability surface). Until a real library handshake is injected,
// this package reports itself as unavailable with an explicit reason and routes
// through the v4 path. It never claims "connected" without a successful
// handshake.
//
// Layering: only L1 dbcore (+ its pure capability packages) is imported. The
// L0 descriptor types are mirrored as local value shapes so a fresh clone can
// build with the versioned dbcore require alone; field names and semantics are
// identical to workspace-spec/proto/embedded.proto and are verified by tests.
package embedded

import (
	"context"
	"errors"
	"fmt"
	"strings"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/driverregistry"
)

// abiInvalidArgument mirrors the L0 PROTOCOL error code used by driverregistry
// and driverdispatch; dbcore has no constant for it in its root package.
const abiInvalidArgument = "ERR_INVALID_ARGUMENT"

// DescriptorTarget is the L0 EmbeddedTarget enum, mirrored by value.
//
// The constants match workspace-spec/gen/go/spec.EmbeddedTarget exactly:
// UNSPECIFIED=0, IN_TREE=1, SIDECAR=2, CGO=3, WASM=4. Keeping the numeric
// identity lets a product pass a generated L0 value with a plain conversion
// without any remapping table (and the identity is pinned by a test).
type DescriptorTarget int32

const (
	TargetUnspecified DescriptorTarget = 0
	TargetInTree      DescriptorTarget = 1
	TargetSidecar     DescriptorTarget = 2
	TargetCGO         DescriptorTarget = 3
	TargetWASM        DescriptorTarget = 4
)

// String renders the L0 enum name for logs/telemetry.
func (t DescriptorTarget) String() string {
	switch t {
	case TargetInTree:
		return "IN_TREE"
	case TargetSidecar:
		return "SIDECAR"
	case TargetCGO:
		return "CGO"
	case TargetWASM:
		return "WASM"
	default:
		return "UNSPECIFIED"
	}
}

// ABIError is the L0 EmbeddedAbiError enum. Only the values the host can
// produce locally are declared; a library may return additional codes, which
// are preserved verbatim in the numeric field of an *ABIError.
type ABIError int32

const (
	ErrUnspecified       ABIError = 0
	ErrABIMismatch       ABIError = 1
	ErrUnknownSymbol     ABIError = 2
	ErrTooLarge          ABIError = 3
	ErrCapabilityNotPure ABIError = 4
	ErrInternal          ABIError = 5
	// ErrNoEmbeddedLibrary is a host-local reason: no library handshake was
	// injected at all. It is NOT a wire code; it is how we stay honest about
	// "not linked yet" instead of pretending an ABI mismatch happened.
	ErrNoEmbeddedLibrary ABIError = 100
	// ErrNegotiationDisabled is a host-local reason: the product deliberately
	// turned the embedded feature switch off (the v5 #7/#8 rollback lever).
	ErrNegotiationDisabled ABIError = 101
)

func (e ABIError) String() string {
	switch e {
	case ErrABIMismatch:
		return "EMBEDDED_ERR_ABI_MISMATCH"
	case ErrUnknownSymbol:
		return "EMBEDDED_ERR_UNKNOWN_SYMBOL"
	case ErrTooLarge:
		return "EMBEDDED_ERR_TOO_LARGE"
	case ErrCapabilityNotPure:
		return "EMBEDDED_ERR_CAPABILITY_NOT_PURE"
	case ErrInternal:
		return "EMBEDDED_ERR_INTERNAL"
	case ErrNoEmbeddedLibrary:
		return "NO_EMBEDDED_LIBRARY"
	case ErrNegotiationDisabled:
		return "NEGOTIATION_DISABLED"
	default:
		return "EMBEDDED_ERR_UNSPECIFIED"
	}
}

// ABIError is an error carrying a stable code, mirroring dscore.Error's
// identity-by-code semantics so callers can test with errors.Is.
type ABIErrorValue struct {
	Code    ABIError
	Message string
}

func (e *ABIErrorValue) Error() string { return e.Code.String() + ": " + e.Message }

func (e *ABIErrorValue) Is(target error) bool {
	t, ok := target.(*ABIErrorValue)
	return ok && t != nil && e != nil && e.Code == t.Code
}

// Header is the L0 EmbeddedAbiHeader value shape.
type Header struct {
	ABIVersion         uint32 `json:"abi_version"`
	MinABIVersion      uint32 `json:"min_abi_version"`
	TargetTriple       string `json:"target_triple"`
	CapabilityRevision string `json:"capability_revision"`
}

// Export is the L0 EmbeddedExport value shape.
type Export struct {
	Symbol     string `json:"symbol"`
	Capability string `json:"capability"`
	Signature  string `json:"signature"`
	Pure       bool   `json:"pure"`
}

// MemoryContract is the L0 EmbeddedMemoryContract value shape.
type MemoryContract struct {
	Ownership        string `json:"ownership"`
	Encoding         string `json:"encoding"`
	MaxRequestBytes  uint32 `json:"max_request_bytes"`
	MaxResponseBytes uint32 `json:"max_response_bytes"`
}

// Descriptor is the L0 EmbeddedAbiDescriptor value shape.
type Descriptor struct {
	Header  Header         `json:"header"`
	Exports []Export       `json:"exports"`
	Memory  MemoryContract `json:"memory"`
}

// Capability names are the seven pure entries of the L0 export list. Driver IO
// is intentionally absent: per embedded.proto, wasm only covers pure compute.
const (
	CapSQLFormat  = "sqlformat"
	CapSQLRisk    = "sqlrisk"
	CapMasking    = "masking"
	CapDataGen    = "datagen"
	CapSchemaDiff = "schemadiff"
	CapFuzzy      = "fuzzy"
	CapKeyset     = "keyset"
)

// ExpectedExports is the L0 canonical export list (symbol, capability, pure).
// It is both a documentation constant and the input for handshake validation:
// a library missing or mislabelling one of these must not be linked.
var ExpectedExports = []Export{
	{Symbol: "dbcore_sqlformat", Capability: CapSQLFormat, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_sqlrisk_check", Capability: CapSQLRisk, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_mask", Capability: CapMasking, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_datagen", Capability: CapDataGen, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_schemadiff", Capability: CapSchemaDiff, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_fuzzy", Capability: CapFuzzy, Signature: "(ptr,len)->ptr", Pure: true},
	{Symbol: "dbcore_keyset", Capability: CapKeyset, Signature: "(ptr,len)->ptr", Pure: true},
}

// Negotiation decides whether the embedded shape is attempted at all, and
// what to do when it is unavailable or its handshake fails.
type Negotiation struct {
	// Enabled is the product-facing switch. false is the documented rollback:
	// the router behaves exactly like the v4 driverregistry path.
	Enabled bool
	// HostABIVersion must lie in [Header.MinABIVersion, Header.ABIVersion].
	// Zero means "use DefaultHostABIVersion".
	HostABIVersion uint32
	// StrictCapabilityRevision requires the library's capability_revision to
	// equal ExpectedCapabilityRevision. When false it is reported but not
	// gated (still useful for products migrating fixtures in stages).
	StrictCapabilityRevision bool
	// Fallback selects the pre-v5 route when embedding is off/unavailable:
	// FallbackSidecar prefers a registered sidecar, FallbackInTree prefers the
	// kernel's first-party factory (the v4 driverregistry default).
	Fallback FallbackPolicy
}

// FallbackPolicy is the v4 route used when embedding is not usable.
type FallbackPolicy string

const (
	// FallbackSidecar preserves v5's cost ordering: embedded → sidecar →
	// in-tree. It STILL honours the "in-tree first-party wins" rule of v4:
	// a sidecar is only chosen for a kind that has no in-tree factory.
	FallbackSidecar FallbackPolicy = "sidecar"
	// FallbackInTree is the plain v4 default (in-tree first, sidecar only for
	// new kinds). It is the safest rollback value.
	FallbackInTree FallbackPolicy = "in-tree"
)

// Policy for the three-state router.
type Policy struct {
	Negotiation Negotiation
	// Library is the injected embedded library seam. nil is normal until the
	// cgo build surface (#4) is delivered; nil must report honestly.
	Library Library
	// Driver is the v4 router used for fallback. nil means a private default
	// backed by driverregistry.New (still L2; no cross-layer import).
	Driver *driverregistry.Registry
}

// Library is the ABI seam a product supplies once the embedded library exists:
// typically a cgo/c-archive wrapper (or a wasm host) that performs the L0
// handshake and exposes pure capability calls.
//
// Handshake is called at most once per Router and its descriptor is cached; a
// mismatch or error is a hard gate, never silently downgraded. Capabilities are
// bytes-in/bytes-out JSON exactly as the L0 memory contract requires; the
// adapter never reinterprets them, so callers can compare wire output with the
// in-process kernel field by field.
type Library interface {
	Handshake(ctx context.Context, header Header) (Descriptor, error)
	Call(ctx context.Context, capability string, request []byte) ([]byte, error)
}

// Caller is the context-carrying form of Library for products that need
// cancellation on the wire. Keeping it in a separate interface lets the tiny
// context-free adapters below satisfy Library for tests and in-process parity.
type Caller interface {
	CallContext(ctx context.Context, capability string, request []byte) ([]byte, error)
}

func (r *Router) libraryCall(ctx context.Context, capability string, request []byte) ([]byte, error) {
	if c, ok := r.library().(Caller); ok {
		return c.CallContext(ctx, capability, request)
	}
	return r.library().Call(ctx, capability, request)
}

// Error constructors keep the stable L0 wire code on failures; callers use
// errors.Is(err, ...) with the sentinels below.
var (
	ErrEmbeddedDisabled          = &ABIErrorValue{Code: ErrNegotiationDisabled, Message: "embedded negotiation disabled"}
	ErrEmbeddedUnavailable       = &ABIErrorValue{Code: ErrNoEmbeddedLibrary, Message: "no embedded library injected"}
	ErrABIMismatchSentinel       = &ABIErrorValue{Code: ErrABIMismatch, Message: "embedded ABI version mismatch"}
	ErrUnknownSymbolSentinel     = &ABIErrorValue{Code: ErrUnknownSymbol, Message: "unknown embedded export symbol"}
	ErrCapabilityNotPureSentinel = &ABIErrorValue{Code: ErrCapabilityNotPure, Message: "embedded capability is not pure"}
)

// IsUnavailable reports whether err means "embedded not usable, fall back".
// Handshake failures caused by an ABI mismatch are NOT grouped here: the L0
// contract explicitly says a mismatch must be rejected, not downgraded.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrEmbeddedDisabled) || errors.Is(err, ErrEmbeddedUnavailable)
}

// Reason explains why a state was not selected. It is intended for diagnostics
// and tests; there is no "maybe" state in the source itself.
type Reason struct {
	Code    ABIError
	Message string
}

func (r Reason) String() string {
	if r.Code == ErrUnspecified && r.Message == "" {
		return "ok"
	}
	return r.Code.String() + ": " + r.Message
}

// Route is the result of a routing decision.
type Route struct {
	Source driverregistry.Source
	// Embedded reports whether the pure capability calls should be served by
	// the linked library. It is false for in-tree/sidecar routes.
	Embedded bool
	// Fallback is true exactly when Route.Source is a v4 route chosen because
	// embedding was disabled or unavailable. Products can log/metric this
	// without guessing from the source alone.
	Fallback bool
	Reason   Reason
}

func (r Route) String() string {
	if r.Embedded {
		return "embedded"
	}
	return string(r.Source)
}

// DefaultHostABIVersion is the host's declared ABI major version. It matches
// the current embedded.proto handshake fixture (hostAbi=1, libAbi=1, min=1).
const DefaultHostABIVersion uint32 = 1

// ExpectedCapabilityRevision is the digest of the embedded-abi conformance
// fixture. A library built from a different revision must be gated when
// StrictCapabilityRevision is set. The value is kept here as a named constant
// so a future spec bump has exactly one place to change.
const ExpectedCapabilityRevision = "embedded-abi@1"

// ValidateDescriptor checks the L0 handshake result: version range, target
// coverage, export list purity and (optionally) capability revision.
func ValidateDescriptor(d Descriptor, hostVersion uint32, strictRevision bool) error {
	if hostVersion == 0 {
		hostVersion = DefaultHostABIVersion
	}
	if d.Header.ABIVersion == 0 || hostVersion < d.Header.MinABIVersion || hostVersion > d.Header.ABIVersion {
		return &ABIErrorValue{Code: ErrABIMismatch,
			Message: fmt.Sprintf("host abi %d outside [%d,%d]", hostVersion, d.Header.MinABIVersion, d.Header.ABIVersion)}
	}
	if strings.TrimSpace(d.Memory.Ownership) == "" || strings.TrimSpace(d.Memory.Encoding) == "" {
		return &ABIErrorValue{Code: ErrInternal, Message: "incomplete memory contract"}
	}
	if strictRevision && d.Header.CapabilityRevision != ExpectedCapabilityRevision {
		return &ABIErrorValue{Code: ErrABIMismatch,
			Message: fmt.Sprintf("capability revision %q, want %q", d.Header.CapabilityRevision, ExpectedCapabilityRevision)}
	}
	bySymbol := make(map[string]Export, len(d.Exports))
	for _, ex := range d.Exports {
		bySymbol[ex.Symbol] = ex
	}
	for _, want := range ExpectedExports {
		got, ok := bySymbol[want.Symbol]
		if !ok {
			return &ABIErrorValue{Code: ErrUnknownSymbol, Message: "missing export " + want.Symbol}
		}
		if got.Capability != want.Capability || got.Signature != want.Signature {
			return &ABIErrorValue{Code: ErrUnknownSymbol, Message: fmt.Sprintf("export %s = %+v", want.Symbol, got)}
		}
		if !got.Pure {
			return &ABIErrorValue{Code: ErrCapabilityNotPure, Message: "export " + want.Symbol + " is not pure"}
		}
	}
	return nil
}

// NormaliseSource maps the L0 enum to the v4 Source vocabulary. It is used by
// products that already speak driverregistry.Source but receive an L0 target
// from configuration.
func NormaliseSource(t DescriptorTarget) (driverregistry.Source, error) {
	switch t {
	case TargetInTree:
		return driverregistry.SourceInTree, nil
	case TargetSidecar:
		return driverregistry.SourceSidecar, nil
	case TargetCGO, TargetWASM:
		return driverregistry.Source("embedded"), nil
	default:
		return "", &dscore.Error{Code: abiInvalidArgument, Message: "embedded: unspecified target"}
	}
}
