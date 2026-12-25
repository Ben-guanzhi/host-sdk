// Package capabilities provides a per-engine capability matrix for the
// workspace's hosts. It mirrors the engine-capabilities JSON Schema in
// workspace-spec/schema/engine-capabilities.schema.json and the dbcore
// capability interfaces (SQLDriver, SQLTxDriver, KVDriver, PackageReader,
// JobReader, SynonymReader, etc.): an engine that does not support a
// capability returns ErrNotSupported at runtime, and this package lets the
// UI decide whether to offer the entry point at all (DBX capability levels,
// Adminer support(), Beekeeper supportedFeatures()).
//
// Layer: L2 (host-sdk). It depends on workspace-spec (L0) for the embedded
// schema and on dbcore (L1) for the DatabaseKind enum; it never imports
// any product or binding package.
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

// EngineCapabilities describes one engine's capabilities.
type EngineCapabilities struct {
	Kind         dscore.DatabaseKind `json:"kind"`
	Level        Level               `json:"level"`
	Capabilities []string            `json:"capabilities"`
	Notes        string              `json:"notes,omitempty"`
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

// Load parses a JSON document matching engine-capabilities.schema.json.
func Load(data []byte) (*Matrix, error) {
	var m Matrix
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("capabilities: parse: %w", err)
	}
	return &m, nil
}


// DefaultMatrix returns a conservative default matrix covering the first-party
// engines. It is used when no external matrix file is provided. Engines not
// listed default to LevelConnect with no fine-grained capabilities.
func DefaultMatrix() *Matrix {
	return &Matrix{
		Engines: []EngineCapabilities{
			{Kind: dscore.KindSQLite, Level: LevelOperate, Capabilities: []string{"schema-search", "table-data-edit", "table-structure-edit", "sql-file-exec", "query-explain", "process-list"}},
			{Kind: dscore.KindPostgres, Level: LevelOperate, Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "field-lineage", "query-explain", "database-create", "user-admin", "process-list", "server-vars", "packages", "jobs", "synonyms"}},
			{Kind: dscore.KindMySQL, Level: LevelOperate, Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars"}},
			{Kind: dscore.KindMSSQL, Level: LevelOperate, Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars", "jobs"}},
			{Kind: dscore.KindOracle, Level: LevelOperate, Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "field-lineage", "query-explain", "database-create", "user-admin", "process-list", "server-vars", "packages", "jobs", "synonyms"}},
			{Kind: dscore.KindRedis, Level: LevelBrowse, Capabilities: []string{"schema-search", "sql-file-exec"}},
			{Kind: dscore.KindDM, Level: LevelOperate, Capabilities: []string{"schema-search", "er-diagram", "table-data-edit", "table-structure-edit", "table-import", "data-transfer", "sql-file-exec", "query-explain", "database-create", "user-admin", "process-list", "server-vars", "packages", "jobs", "synonyms"}},
			{Kind: dscore.KindClickHouse, Level: LevelUnderstand, Capabilities: []string{"schema-search", "er-diagram", "sql-file-exec", "query-explain"}},
			{Kind: dscore.KindDuckDB, Level: LevelOperate, Capabilities: []string{"schema-search", "table-data-edit", "table-structure-edit", "sql-file-exec", "query-explain"}},
			{Kind: dscore.KindTrino, Level: LevelUnderstand, Capabilities: []string{"schema-search", "sql-file-exec", "query-explain"}},
			{Kind: dscore.KindMongo, Level: LevelBrowse, Capabilities: []string{"schema-search", "sql-file-exec"}},
		},
	}
}