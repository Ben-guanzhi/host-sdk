package catalogsnap

import (
	"errors"
	"testing"
)

func TestSortMatches(t *testing.T) {
	rows := []Match{
		{Database: "b", Schema: "public", Lower: "z"},
		{Database: "a", Schema: "public", Lower: "y"},
		{Database: "a", Schema: "public", Lower: "x"},
	}
	SortMatches(rows)
	want := []string{"a/x", "a/y", "b/z"}
	for i, row := range rows {
		got := row.Database + "/" + row.Lower
		if got != want[i] {
			t.Errorf("row %d = %q, want %q", i, got, want[i])
		}
	}
}

func TestSnapshotIsMarkedNotImplemented(t *testing.T) {
	var c Cache
	_, err := c.Snapshot(nil, "conn", Limits{})
	if !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("Snapshot error = %v, want ErrNotImplemented", err)
	}
}
