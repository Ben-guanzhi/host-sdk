package extension

// LoadManifest is the extension-facing facade over the neutral manifest
// contract layer (internal/manifest). It exists so extension consumers keep
// importing this package; the validation itself is not duplicated here.
//
// ADR-001 R8: core packages must not import the extension package. tools/
// previously violated this by calling extension.LoadManifest; it now calls
// internal/manifest directly (see tools/manifest.go).

import (
	"github.com/Ben-guanzhi/host-sdk/internal/manifest"
	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"
)

// ErrInvalidManifest is kept as an alias of the neutral layer's sentinel so
// existing error comparisons keep working.
var ErrInvalidManifest = manifest.ErrInvalidManifest

// ManifestError is kept as an alias of the neutral layer's error type.
type ManifestError = manifest.ManifestError

// LoadManifest validates a manifest against the embedded workspace-spec
// schema and returns it as the generated type.
func LoadManifest(data []byte) (*spec.ExtensionManifest, error) {
	return manifest.LoadManifest(data)
}
