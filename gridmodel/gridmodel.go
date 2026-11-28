// Package gridmodel holds the product-agnostic shape of a result grid: the
// columns a query returned, its rows, and the text cursors used for keyset
// paging. It mirrors workspace-spec/proto/grid.proto and carries no rendering
// or engine-specific knowledge — a host binding maps these onto widgets.
//
// Migration status: SKELETON. These are the neutral shapes the lifted paging
// and changes packages speak; the value/row conversion helpers are thin
// delegations to dbcore's public model, and anything involving a live session
// remains with the product adapter.
package gridmodel

import (
	"fmt"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

// Column is the presence-only descriptor a query result carries. Nullable and
// the primary-key flag are reported by the catalog/SQL layer; IsDecimal marks
// an exact-decimal column whose cells cross the wire as digit text.
type Column struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Nullable     bool   `json:"nullable"`
	IsPrimaryKey bool   `json:"isPrimaryKey,omitempty"`
	IsDecimal    bool   `json:"isDecimal,omitempty"`
	Table        string `json:"table,omitempty"`
}

// Row is one result row. Cells are kept as interface{} because drivers return
// int64, float64, []byte, string and nil; product bindings decide how to paint
// each one. Cursor-bearing cells always travel as text (see Key).
type Row []interface{}

// KeysetCursor is the opaque text position echoed by the client. A 64-bit key
// must not become a JSON number, so every component is a string.
type KeysetCursor []string

// KeyKind tells how a key column's values are read back and compared.
type KeyKind int

const (
	KeyKindNotSeekable KeyKind = iota
	KeyKindInteger
	KeyKindText
)

// SeekKey is one column of a page's key: the result/catalog name and how its
// values round-trip through a text cursor.
type SeekKey struct {
	Name       string
	Kind       KeyKind
	Descending bool
}

// Page is one page of a grid: columns in result order, rows, and the cursors
// captured from its first and last row. HasMore is reported by the host; the
// SDK does not guess whether the server has further rows.
type Page struct {
	Columns []Column     `json:"columns"`
	Rows    []Row        `json:"rows"`
	Start   KeysetCursor `json:"startCursor,omitempty"`
	End     KeysetCursor `json:"endCursor,omitempty"`
	HasMore bool         `json:"hasMore"`
}

// QueryPageRequest is the neutral request a host sends to fetch one page.
// Cursor empty means first page; KeyColumns come from the catalog, not the
// client, so a caller cannot invent a seek key.
type QueryPageRequest struct {
	SessionID  string       `json:"sessionId"`
	Database   string       `json:"database"`
	SQL        string       `json:"sql"`
	Limit      int          `json:"limit"`
	Cursor     KeysetCursor `json:"cursor,omitempty"`
	Backward   bool         `json:"backward,omitempty"`
	KeyColumns []Column     `json:"keyColumns,omitempty"`
}

// FromKernelColumns adapts dbcore's catalog/result column descriptor to the
// SDK shape. It is the only place the two column vocabularies meet.
func FromKernelColumns(in []dscore.ColumnInfo) []Column {
	out := make([]Column, 0, len(in))
	for _, c := range in {
		out = append(out, Column{
			Name:         c.Name,
			Type:         c.Type,
			Nullable:     c.Nullable,
			IsPrimaryKey: c.IsPrimaryKey,
			Table:        c.Table,
		})
	}
	return out
}

// ToKernelColumns is the inverse adapter, used when the SDK calls a kernel
// capability that takes dbcore.ColumnInfo (e.g. dbcore/keyset).
func ToKernelColumns(in []Column) []dscore.ColumnInfo {
	out := make([]dscore.ColumnInfo, 0, len(in))
	for _, c := range in {
		out = append(out, dscore.ColumnInfo{
			Name:         c.Name,
			Type:         c.Type,
			Nullable:     c.Nullable,
			IsPrimaryKey: c.IsPrimaryKey,
			Table:        c.Table,
		})
	}
	return out
}

// RowsFromKernel converts a kernel result's rows into grid rows. A cell is
// unwrapped to the Go value its Kind carries (nil for ValNull); the host
// binding decides how each kind is painted.
func RowsFromKernel(in [][]dscore.Value) []Row {
	out := make([]Row, 0, len(in))
	for _, r := range in {
		row := make(Row, 0, len(r))
		for _, v := range r {
			row = append(row, kernelCell(v))
		}
		out = append(out, row)
	}
	return out
}

func kernelCell(v dscore.Value) interface{} {
	switch {
	case v.Kind == dscore.ValNull:
		return nil
	case v.Kind == dscore.ValInt:
		return v.I
	case v.Kind == dscore.ValFloat:
		return v.F
	case v.Kind == dscore.ValText:
		return v.S
	case v.Kind == dscore.ValBlob:
		return v.B
	case v.Kind == dscore.ValTime:
		return v.T
	case v.Kind == dscore.ValBool:
		return v.Bool
	case v.Kind == dscore.ValDecimal:
		return v.S
	default:
		return v.String()
	}
}

// Render is NOT YET IMPLEMENTED. Turning a Page into a platform-specific
// table belongs to the L3 host binding, not to the SDK.
func Render(Page) (interface{}, error) {
	return nil, fmt.Errorf("%w: gridmodel.Render belongs to the host binding", sdkerror.ErrNotImplemented)
}
