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
		{dscore.KindRedis, "schema-search", true},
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

