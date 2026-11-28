package filters

import (
	"strings"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/catalog"
)

func TestContainsPatternEscapesWildcards(t *testing.T) {
	got := ContainsPattern("100%_x")
	if want := "%100/%/_x%"; got != want {
		t.Errorf("ContainsPattern = %q, want %q", got, want)
	}
}

func TestMatchColumnsIsCaseInsensitive(t *testing.T) {
	cols := []catalog.ColumnInfo{{Name: "UserName", Type: "VARCHAR(64)"}}
	conds := []Condition{{Column: " username ", Op: Eq, Value: "bob"}}
	matched, err := MatchColumns(cols, conds)
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 1 || matched[0].Name != "UserName" {
		t.Errorf("matched = %+v", matched)
	}
	if _, err := MatchColumns(cols, []Condition{{Column: "ghost", Op: Eq}}); err == nil {
		t.Error("unknown column should be refused")
	}
}

func TestWhereRendersAndQuotes(t *testing.T) {
	cols := []catalog.ColumnInfo{
		{Name: "user_name", Type: "VARCHAR(64)"},
		{Name: "age", Type: "INT"},
	}
	got, err := Where("postgres", "users", cols, []Condition{
		{Column: "user_name", Op: Eq, Value: "O'Reilly"},
		{Column: "age", Op: GTE, Value: "18"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{" WHERE ", `"user_name" = 'O''Reilly'`, `"age" >= 18`, " AND "} {
		if !strings.Contains(got, frag) {
			t.Errorf("Where = %q, missing %q", got, frag)
		}
	}
}

func TestWhereNullAndContains(t *testing.T) {
	cols := []catalog.ColumnInfo{{Name: "deleted_at", Type: "DATETIME"}}
	got, err := Where("postgres", "t", cols, []Condition{{Column: "deleted_at", Op: IsNull}})
	if err != nil || !strings.Contains(got, "IS NULL") {
		t.Fatalf("IsNull Where = %q, %v", got, err)
	}
	numCols := []catalog.ColumnInfo{{Name: "age", Type: "INT"}}
	got, err = Where("postgres", "t", numCols, []Condition{{Column: "age", Op: Eq, Value: " "}})
	if err != nil || !strings.Contains(got, "IS NULL") {
		t.Fatalf("empty numeric Where = %q, %v", got, err)
	}
}

func TestWhereRefusesUnknownColumnAndNumericContains(t *testing.T) {
	cols := []catalog.ColumnInfo{{Name: "age", Type: "INT"}}
	if _, err := Where("postgres", "t", cols, []Condition{{Column: "ghost", Op: Eq, Value: "1"}}); err == nil {
		t.Error("unknown column must be refused")
	}
	if _, err := Where("postgres", "t", cols, []Condition{{Column: "age", Op: Contains, Value: "1"}}); err == nil {
		t.Error("contains on numeric column must be refused")
	}
}

func TestWhereSQLServerUsesBracketEscape(t *testing.T) {
	cols := []catalog.ColumnInfo{{Name: "name", Type: "VARCHAR(64)"}}
	got, err := Where("mssql", "t", cols, []Condition{{Column: "name", Op: Contains, Value: "100%"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "ESCAPE") || !strings.Contains(got, "[%]") {
		t.Errorf("mssql contains = %q, want bracket escape without ESCAPE", got)
	}
}
