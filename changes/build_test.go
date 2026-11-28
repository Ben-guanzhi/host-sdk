package changes

import (
	"strings"
	"testing"
)

func buildTypes() map[string]string {
	return map[string]string{"id": "integer", "name": "text", "qty": "integer", "note": "text"}
}

// (a) UPDATE with a key WHERE and the optimistic guard: every edited, non-key
// column must still hold the value the grid read.
func TestBuildUpdateWithKeyAndGuard(t *testing.T) {
	statements, err := Build("sqlite", `"items"`, []string{"id", "name", "qty"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: KindUpdate, Original: []interface{}{int64(1), "a", int64(5)}, Edits: []CellEdit{{Column: "name", Value: "b"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 1 {
		t.Fatalf("statements = %v", statements)
	}
	want := `UPDATE "items" SET "name" = 'b' WHERE "id" = 1 AND "name" = 'a'`
	if statements[0] != want {
		t.Errorf("update = %q, want %q", statements[0], want)
	}
}

// (b) INSERT writes only the columns the grid filled in, letting defaults and
// auto-increment keys work.
func TestBuildInsertOnlyEditedColumns(t *testing.T) {
	statements, err := Build("sqlite", `"items"`, []string{"id", "name", "qty"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: KindInsert, Edits: []CellEdit{{Column: "name", Value: "c"}, {Column: "qty", Value: float64(7)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 1 {
		t.Fatalf("statements = %v", statements)
	}
	want := `INSERT INTO "items" ("name", "qty") VALUES ('c', 7)`
	if statements[0] != want {
		t.Errorf("insert = %q, want %q", statements[0], want)
	}
}

// (c) DELETE is located by the key predicate only, with no optimistic guard.
func TestBuildDeleteWithKeyWhere(t *testing.T) {
	statements, err := Build("sqlite", `"items"`, []string{"id", "name"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: KindDelete, Original: []interface{}{int64(3), "d"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 1 {
		t.Fatalf("statements = %v", statements)
	}
	want := `DELETE FROM "items" WHERE "id" = 3`
	if statements[0] != want {
		t.Errorf("delete = %q, want %q", statements[0], want)
	}
}

// (d) An unrecognised kind must not quietly become an UPDATE.
func TestBuildRefusesUnknownRowKind(t *testing.T) {
	_, err := Build("sqlite", `"t"`, []string{"id"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: "upsert", Original: []interface{}{int64(1)}},
	})
	if err == nil || !strings.Contains(err.Error(), "unknown row change kind") {
		t.Fatalf("err = %v", err)
	}
}

// (e) A batch with nothing to save is refused.
func TestBuildRefusesNothingToSave(t *testing.T) {
	if _, err := Build("sqlite", `"t"`, []string{"id"}, []string{"id"}, buildTypes(), nil); err == nil || !strings.Contains(err.Error(), "nothing to save") {
		t.Fatalf("err = %v", err)
	}
	// A row whose edits all cancelled out also leaves nothing to write.
	if _, err := Build("sqlite", `"t"`, []string{"id"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: KindUpdate, Original: []interface{}{int64(1)}, Edits: nil},
	}); err == nil || !strings.Contains(err.Error(), "nothing to save") {
		t.Fatalf("empty-update err = %v", err)
	}
}

// (f) An alias/computed column is not a plain table column, so it is refused.
func TestBuildRefusesComputedColumn(t *testing.T) {
	_, err := Build("sqlite", `"t"`, []string{"id", "upper(name)"}, []string{"id"}, buildTypes(), []RowChange{
		{Kind: KindUpdate, Original: []interface{}{int64(1), "A"}, Edits: []CellEdit{{Column: "upper(name)", Value: "B"}}},
	})
	if err == nil || !strings.Contains(err.Error(), "not a plain column") {
		t.Fatalf("err = %v", err)
	}
}
