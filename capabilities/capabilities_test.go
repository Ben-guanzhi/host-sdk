package capabilities

import (
	"testing"

	dscore "github.com/Ben-guanzhi/dbcore"
)

func TestHasCapability(t *testing.T) {
	m := DefaultMatrix()

	tests := []struct {
		kind dscore.DatabaseKind
		cap  string
		want bool
	}{
		{dscore.KindPostgres, "schema-search", true},
		{dscore.KindPostgres, "nonexistent-cap", false},
		{dscore.KindSQLite, "table-data-edit", true},
		{dscore.KindRedis, "table-data-edit", false},
		{dscore.KindRedis, "kv-browse", true},
		{dscore.KindRedis, "schema-search", false},
		{dscore.KindMongo, "table-data-edit", false},
	}

	for _, tt := range tests {
		got := m.Has(tt.kind, tt.cap)
		if got != tt.want {
			t.Errorf("Has(%s, %s) = %v, want %v", tt.kind, tt.cap, got, tt.want)
		}
	}
}

func TestLevelOf(t *testing.T) {
	m := DefaultMatrix()

	if got := m.LevelOf(dscore.KindPostgres); got != LevelOperate {
		t.Errorf("LevelOf(postgres) = %v, want %v", got, LevelOperate)
	}
	if got := m.LevelOf(dscore.KindRedis); got != LevelBrowse {
		t.Errorf("LevelOf(redis) = %v, want %v", got, LevelBrowse)
	}
	if got := m.LevelOf(dscore.DatabaseKind("nonexistent")); got != LevelConnect {
		t.Errorf("LevelOf(nonexistent) = %v, want %v", got, LevelConnect)
	}
}

func TestLoad(t *testing.T) {
	data := []byte(`{"engines":[{"kind":"postgres","level":"operate","capabilities":["schema-search"]}]}`)
	m, err := Load(data)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !m.Has(dscore.KindPostgres, "schema-search") {
		t.Error("expected postgres to have schema-search")
	}
	if m.Has(dscore.KindPostgres, "table-data-edit") {
		t.Error("expected postgres to not have table-data-edit")
	}
}

func TestDefaultMatrixCoversEveryEngineKind(t *testing.T) {
	m := DefaultMatrix()
	kinds := []dscore.DatabaseKind{
		dscore.KindSQLite, dscore.KindPostgres, dscore.KindMySQL,
		dscore.KindMSSQL, dscore.KindOracle, dscore.KindRedis,
		dscore.KindDM, dscore.KindClickHouse, dscore.KindDuckDB,
		dscore.KindTrino, dscore.KindMongo,
	}
	seen := map[dscore.DatabaseKind]bool{}
	for _, e := range m.Engines {
		if seen[e.Kind] {
			t.Fatalf("matrix duplicates %q", e.Kind)
		}
		seen[e.Kind] = true
		for _, cap := range e.Capabilities {
			if cap == "" {
				t.Fatalf("%q entry has an empty capability", e.Kind)
			}
		}
	}
	for _, k := range kinds {
		if !seen[k] {
			t.Errorf("matrix missing entry for %q", k)
		}
	}
}

func TestDefaultMatrixClaimsMatchDbcoreInterfaces(t *testing.T) {
	m := DefaultMatrix()

	// RowWriter + BatchWriter are satisfied by exactly these engines (verified
	// against dbcore v0.21.0); the hosts' batched grid and import paths need
	// both, so write capabilities are claimed for them alone.
	hasWrite := map[dscore.DatabaseKind]bool{
		dscore.KindSQLite: true, dscore.KindPostgres: true, dscore.KindMySQL: true,
		dscore.KindMSSQL: true, dscore.KindOracle: true, dscore.KindDM: true,
	}
	for _, cap := range []string{"table-data-edit", "table-import", "data-transfer", "sql-file-exec"} {
		for kind := range hasWrite {
			if !m.Has(kind, cap) {
				t.Errorf("%q claims %q but no RowWriter/BatchWriter backs it", kind, cap)
			}
		}
	}
	for _, kind := range []dscore.DatabaseKind{dscore.KindClickHouse, dscore.KindDuckDB, dscore.KindTrino, dscore.KindMongo} {
		if m.Has(kind, "table-data-edit") || m.Has(kind, "sql-file-exec") {
			t.Errorf("%q must not claim table-data-edit / sql-file-exec without RowWriter", kind)
		}
	}
	if m.Has(dscore.KindOracle, "database-create") {
		t.Error("oracle must not claim database-create (DBCA only)")
	}
	if m.Has(dscore.KindSQLite, "database-create") {
		t.Error("sqlite must not claim database-create (use sqlite.Open)")
	}
	if m.Has(dscore.KindRedis, "schema-search") || m.Has(dscore.KindRedis, "sql-file-exec") {
		t.Error("redis must not claim schema-search or sql-file-exec")
	}
	if m.Has(dscore.KindOracle, "user-admin") || m.Has(dscore.KindOracle, "process-list") || m.Has(dscore.KindOracle, "server-vars") {
		t.Error("oracle must not claim user-admin / process-list / server-vars")
	}
	if m.Has(dscore.KindDM, "jobs") || m.Has(dscore.KindDM, "process-list") || m.Has(dscore.KindDM, "query-explain") {
		t.Error("dm must not claim jobs / process-list / query-explain")
	}
	if m.Has(dscore.KindPostgres, "packages") || m.Has(dscore.KindPostgres, "jobs") || m.Has(dscore.KindPostgres, "synonyms") {
		t.Error("postgres must not claim packages / jobs / synonyms")
	}
}

func TestVerificationStates(t *testing.T) {
	m := DefaultMatrix()

	expected := map[dscore.DatabaseKind]Verification{
		dscore.KindSQLite:     VerificationVerified,
		dscore.KindPostgres:   VerificationVerified,
		dscore.KindMySQL:      VerificationVerified,
		dscore.KindMSSQL:      VerificationVerified,
		dscore.KindOracle:     VerificationVerified,
		dscore.KindRedis:      VerificationUnknown,
		dscore.KindDM:         VerificationUnknown,
		dscore.KindClickHouse: VerificationUnknown,
		dscore.KindDuckDB:     VerificationUnknown,
		dscore.KindTrino:      VerificationUnknown,
		dscore.KindMongo:      VerificationUnknown,
	}
	for kind, want := range expected {
		if got := m.VerificationOf(kind); got != want {
			t.Errorf("VerificationOf(%q) = %q, want %q", kind, got, want)
		}
	}
	if got := m.VerificationOf(dscore.DatabaseKind("no-such-engine")); got != VerificationUnknown {
		t.Errorf("unknown engine = %q, want unknown", got)
	}
}
