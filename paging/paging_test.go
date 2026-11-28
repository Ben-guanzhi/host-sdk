package paging

import (
	"testing"

	"github.com/Ben-guanzhi/host-sdk/catalog"
	"github.com/Ben-guanzhi/host-sdk/gridmodel"
)

func TestSeekableKeyType(t *testing.T) {
	tests := []struct {
		colType string
		want    Kind
	}{
		{"BIGINT", Integer},
		{"int unsigned", Integer},
		{"serial", Integer},
		{"VARCHAR(64)", Text},
		{"character varying", Text},
		{"TEXT", Text},
		{"DOUBLE", NotSeekable},
		{"DECIMAL(20,4)", NotSeekable},
		{"DATETIME", NotSeekable},
		{"BLOB", NotSeekable},
	}
	for _, tc := range tests {
		if got := SeekableKeyType(tc.colType); got != tc.want {
			t.Errorf("SeekableKeyType(%q) = %v, want %v", tc.colType, got, tc.want)
		}
	}
}

func TestKeysFromCatalogAdaptsPrimaryKeys(t *testing.T) {
	cols := []catalog.ColumnInfo{
		{Name: "id", Type: "BIGINT", IsPrimaryKey: true},
		{Name: "name", Type: "VARCHAR(64)"},
	}
	keys := Keys("postgres", cols, nil)
	if len(keys) != 1 {
		t.Fatalf("got %d keys, want 1", len(keys))
	}
	if keys[0].Name != "id" || keys[0].Kind != Integer {
		t.Errorf("key = %+v, want id/Integer", keys[0])
	}
}

func TestKeysFromGridAndWhere(t *testing.T) {
	cols := []gridmodel.Column{
		{Name: "id", Type: "BIGINT", IsPrimaryKey: true},
		{Name: "tenant", Type: "VARCHAR(32)", IsPrimaryKey: true},
	}
	keys := KeysFromGrid("mysql", cols, nil)
	if len(keys) != 2 {
		t.Fatalf("got %d keys, want 2", len(keys))
	}
	where, args, err := Where("mysql", keys, []string{"42", "acme"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "(`id` > ? OR (`id` = ? AND `tenant` > ?))"
	if where != want {
		t.Errorf("Where = %q, want %q", where, want)
	}
	if len(args) != 3 {
		t.Errorf("got %d args, want 3", len(args))
	}
}
