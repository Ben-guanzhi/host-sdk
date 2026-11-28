// Package paging adapts the kernel's keyset paging (dbcore/keyset) to the
// Host SDK's neutral grid/catalog shapes. It is the lifted successor of
// TableProGo's internal/paging: call sites and tests keep their API, while the
// seek algorithm — cursor round-tripping, composite-key expansion and per-engine
// parameter spelling — stays only in the kernel.
//
// Migration status: IMPLEMENTED as a thin adapter. No engine knowledge lives
// here; adding a new key type or dialect is a dbcore change.
package paging

import (
	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/keyset"
	"github.com/Ben-guanzhi/host-sdk/catalog"
	"github.com/Ben-guanzhi/host-sdk/gridmodel"
)

// Kind is how a key column's values are read back and compared.
type Kind = keyset.Kind

const (
	NotSeekable = keyset.NotSeekable
	Integer     = keyset.Integer
	Text        = keyset.Text
)

// Key is one column of the page's key.
type Key = keyset.Key

// Keys returns the seek key for a page's primary-key columns, or nil when the
// page must be read by OFFSET. The catalog column shape is adapted onto
// dbcore.ColumnInfo at the boundary.
func Keys(dbType string, columns []catalog.ColumnInfo, columnsErr error) []Key {
	kcols := make([]dbcore.ColumnInfo, len(columns))
	for i, col := range columns {
		kcols[i] = dbcore.ColumnInfo{
			Name:         col.Name,
			Type:         col.Type,
			IsPrimaryKey: col.IsPrimaryKey,
		}
	}
	return keyset.Keys(dbType, kcols, columnsErr)
}

// KeysFromGrid is Keys for callers that only have result-grid columns.
func KeysFromGrid(dbType string, columns []gridmodel.Column, columnsErr error) []Key {
	kcols := make([]dbcore.ColumnInfo, len(columns))
	for i, col := range columns {
		kcols[i] = dbcore.ColumnInfo{
			Name:         col.Name,
			Type:         col.Type,
			IsPrimaryKey: col.IsPrimaryKey,
		}
	}
	return keyset.Keys(dbType, kcols, columnsErr)
}

// SeekableKeyType admits whole numbers and text by their declared type; floats,
// decimals, dates and binaries are refused rather than guessed at.
func SeekableKeyType(colType string) Kind { return keyset.SeekableKeyType(colType) }

// Order orders a seek by the key, descending when stepping backwards.
func Order(keys []Key, backward bool) string { return keyset.Order(keys, backward) }

// Where keeps the rows strictly after (or before) a cursor. Values go in as
// parameters, never pasted text.
func Where(dbType string, keys []Key, cursor []string, backward bool) (string, []interface{}, error) {
	return keyset.Where(dbType, keys, cursor, backward)
}

// PageCursors reads the key of the first and last row of a page back into the
// cursors the next step is taken from. Columns are result column names in order.
func PageCursors(rows [][]interface{}, keys []Key, columns []gridmodel.Column) (start, end []string) {
	names := make([]string, len(columns))
	for i, col := range columns {
		names[i] = col.Name
	}
	return keyset.PageCursors(rows, keys, names)
}

// PageCursorsFromNames is PageCursors for callers that already hold plain names.
func PageCursorsFromNames(rows [][]interface{}, keys []Key, columns []string) (start, end []string) {
	return keyset.PageCursors(rows, keys, columns)
}

// ReversePage puts a page read backwards back into the order the caller shows.
func ReversePage(rows [][]interface{}) { keyset.ReversePage(rows) }
