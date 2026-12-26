// Package capabilities provides a per-engine capability matrix for the
// workspace's hosts. It mirrors the engine-capabilities JSON Schema in
// workspace-spec/schema/engine-capabilities.schema.json and the dbcore
// capability interfaces (SQLDriver, SQLTxDriver, KVDriver, PackageReader,
// JobReader, SynonymReader, etc.): an engine that does not support a
// capability returns ErrNotSupported at runtime, and this package lets the
// UI decide whether to offer the entry point at all (DBX capability levels,
// Adminer support(), Beekeeper supportedFeatures()).
//
// Layer: L2 (host-sdk). It follows the L0 schema and depends on dbcore (L1)
// for the DatabaseKind enum; it never imports any product or binding package.
package capabilities

import (
	"encoding/json"
	"fmt"

	dscore "github.com/Ben-guanzhi/dbcore"
)

// Level is a DBX-style capability level.
type Level string

const (
	LevelConnect    Level = "connect"
	LevelBrowse     Level = "browse"
	LevelUnderstand Level = "understand"
	LevelOperate    Level = "operate"
)

// Verification records how much evidence backs an engine entry, matching the
// `verification` enum of engine-capabilities.schema.json. "unknown" is the
// honest default: never claim verified or unsupported without proof.
type Verification string

const (
	VerificationVerified    Verification = "verified"
	VerificationUnsupported Verification = "unsupported"
	VerificationUnknown     Verification = "unknown"
)

// EngineCapabilities describes one engine's capabilities.
type EngineCapabilities struct {
	Kind         dscore.DatabaseKind `json:"kind"`
	Level        Level               `json:"level"`
	Capabilities []string            `json:"capabilities"`
	Notes        string              `json:"notes,omitempty"`
	Verification Verification        `json:"verification,omitempty"`
}

// Matrix is the full per-engine capability matrix.
type Matrix struct {
	Engines []EngineCapabilities `json:"engines"`
}

// Has reports whether the given engine supports the named capability.
func (m *Matrix) Has(kind dscore.DatabaseKind, cap string) bool {
	for _, e := range m.Engines {
		if e.Kind != kind {
			continue
		}
		for _, c := range e.Capabilities {
			if c == cap {
				return true
			}
		}
		return false
	}
	return false
}

// LevelOf returns the capability level for the given engine.
func (m *Matrix) LevelOf(kind dscore.DatabaseKind) Level {
	for _, e := range m.Engines {
		if e.Kind == kind {
			return e.Level
		}
	}
	return LevelConnect
}

// VerificationOf returns the evidence status of the entry for kind. An engine
// without an entry — or one that omits the field — reports VerificationUnknown.
func (m *Matrix) VerificationOf(kind dscore.DatabaseKind) Verification {
	for _, e := range m.Engines {
		if e.Kind == kind {
			if e.Verification == "" {
				return VerificationUnknown
			}
			return e.Verification
		}
	}
	return VerificationUnknown
}

// Load parses a JSON document matching engine-capabilities.schema.json.
func Load(data []byte) (*Matrix, error) {
	var m Matrix
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("capabilities: parse: %w", err)
	}
	return &m, nil
}

// DefaultMatrix returns a conservative default matrix covering every dbcore
// engine kind. Claims are grounded in dbcore's optional capability interfaces
// and sqltext recipes (verified by compile-time interface assertions against
// dbcore v0.21.0), plus the product execution paths that consume them:
//
//   - process-list / server-vars / user-admin / packages / jobs / synonyms
//     mirror AsProcessLister / AsServerVariables / AsUserAdmin /
//     AsPackageReader / AsJobReader / AsSynonymReader. An interface that is
//     satisfied but returns an error at runtime (Oracle's CreateDatabase,
//     for example) is NOT claimed.
//   - query-explain requires a working sqltext.ExplainQuery recipe.
//   - schema-search requires a working sqltext.SearchObjectsQuery recipe.
//   - table-data-edit / table-import / data-transfer require the kernel's
//     RowWriter / BatchWriter surface that the hosts' batched grid and import
//     paths use.
//
// Verification follows the honest-boundary discipline of the §10.2a capability
// matrix: "verified" means the claims were confirmed against a live engine;
// everything else stays "unknown" until a live probe backs it. Engines with
// no matrix-backed capability keep an empty list rather than guessing.
func DefaultMatrix() *Matrix {
	return &Matrix{
		Engines: []EngineCapabilities{
			{Kind: dscore.KindSQLite, Level: LevelOperate, Verification: VerificationVerified,
				Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain"},
				Notes:        "In-process live tests run in CI; database creation uses sqlite.Open, not a client session."},
			{Kind: dscore.KindPostgres, Level: LevelOperate, Verification: VerificationVerified,
				Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars"}},
			{Kind: dscore.KindMySQL, Level: LevelOperate, Verification: VerificationVerified,
				Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars"}},
			{Kind: dscore.KindMSSQL, Level: LevelOperate, Verification: VerificationVerified,
				Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars"}},
			{Kind: dscore.KindOracle, Level: LevelOperate, Verification: VerificationVerified,
				Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "packages", "jobs", "synonyms"},
				Notes:        "No client-side database creation, UserAdmin, ProcessLister, or ServerVariablesReader in dbcore."},
			{Kind: dscore.KindRedis, Level: LevelBrowse, Verification: VerificationUnknown,
				Capabilities: []string{"kv-browse"},
				Notes:        "Key/value browsing only; no SQL catalog, search, or EXPLAIN recipe."},
			{Kind: dscore.KindDM, Level: LevelOperate, Verification: VerificationUnknown,
				Capabilities: []string{"er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec"},
				Notes:        "No ExtraMetadataReader, TriggerLister, ProcessLister, ServerVariablesReader, UserAdmin, JobReader, or EXPLAIN recipe in dbcore; live dbcore probe pending a licensed DM8 image."},
			{Kind: dscore.KindClickHouse, Level: LevelUnderstand, Verification: VerificationUnknown,
				Capabilities: []string{},
				Notes:        "Read-only SQLDriver surface in this matrix; no batch writes, catalog search, or EXPLAIN recipe."},
			{Kind: dscore.KindDuckDB, Level: LevelUnderstand, Verification: VerificationUnknown,
				Capabilities: []string{},
				Notes:        "Read-only SQLDriver surface in this matrix; no batch writes, catalog search, or EXPLAIN recipe."},
			{Kind: dscore.KindTrino, Level: LevelUnderstand, Verification: VerificationUnknown,
				Capabilities: []string{},
				Notes:        "Read-only SQLDriver surface in this matrix; no batch writes, catalog search, or EXPLAIN recipe."},
			{Kind: dscore.KindMongo, Level: LevelBrowse, Verification: VerificationUnknown,
				Capabilities: []string{},
				Notes:        "Document engine; Execute parses Mongo commands rather than SQL files."},
		},
	}
}
