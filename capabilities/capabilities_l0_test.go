package capabilities

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	dscore "github.com/Ben-guanzhi/dbcore"
)

// TestDefaultMatrixMatchesL0SchemaSamples cross-checks the default matrix
// against the real L0 engine-capabilities fixtures (workspace-spec/schema/
// fixtures/engine-capabilities/valid/*). It is the "byte 对拍" gate the
// remediation plan prescribes: every engine/level/capability the L0 schema
// sample names must be a subset of what the matrix claims. Verification is
// deliberately NOT compared — it is evidence-gated (honest boundary), not
// schema-gated.
func TestDefaultMatrixMatchesL0SchemaSamples(t *testing.T) {
	base := filepath.Join("..", "workspace-spec", "schema", "fixtures", "engine-capabilities", "valid")
	files, err := filepath.Glob(filepath.Join(base, "*.json"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(files) == 0 {
		t.Skipf("workspace-spec checkout not present at %s; skipping L0 cross-contract check", base)
	}
	def := DefaultMatrix()
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("%s: read: %v", f, err)
		}
		var sample Matrix
		if err := json.Unmarshal(raw, &sample); err != nil {
			t.Fatalf("%s: parse: %v", f, err)
		}
		for _, e := range sample.Engines {
			var defEntry *EngineCapabilities
			for i := range def.Engines {
				if def.Engines[i].Kind == e.Kind {
					defEntry = &def.Engines[i]
					break
				}
			}
			if defEntry == nil {
				t.Errorf("%s: matrix has no entry for %q", filepath.Base(f), e.Kind)
				continue
			}
			if defEntry.Level != e.Level {
				t.Errorf("%s: engine %q level %q, matrix says %q", filepath.Base(f), e.Kind, e.Level, defEntry.Level)
			}
			for _, c := range e.Capabilities {
				if !def.Has(e.Kind, c) {
					t.Errorf("%s: engine %q capability %q is in the L0 sample but absent from the matrix", filepath.Base(f), e.Kind, c)
				}
			}
		}
	}
	// Silence unused import if Load disappears; keep dscore referenced via
	// the helper below (no-op assertion that the kind enum round-trips).
	_ = fmt.Sprintf("engines=%d", len(def.Engines))
	_ = dscore.KindSQLite
}
