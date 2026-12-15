// Package catalog holds the metadata shapes that product hosts exchange with
// the kernel: tables, columns, indexes, foreign keys, triggers, checks and the
// reconstructed DDL. It is the product-agnostic replacement for TableProGo's
// internal/catalogmodel; JSON tags are kept so existing clients are unchanged.
//
// Migration status: SKELETON. Shapes are here; the catalog reading itself stays
// behind dbcore's SQLDriver capability (ListTables / ListColumns / …). The
// FromKernel* adapters are the thin delegation boundary products use.
package catalog

import (
	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/gridmodel"
	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

// TableInfo is one object in the navigator.
type TableInfo struct {
	Name    string `json:"name"`
	Schema  string `json:"schema"`
	Type    string `json:"type"`
	Comment string `json:"comment"`
}

// ColumnInfo describes one column of a table. A column's identity is
// (Table, Name); catalog paths always fill Table.
type ColumnInfo struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Nullable     bool   `json:"nullable"`
	DefaultValue string `json:"defaultValue,omitempty"`
	IsPrimaryKey bool   `json:"isPrimaryKey"`
	Comment      string `json:"comment"`
	Table        string `json:"table,omitempty"`
}

// IndexInfo describes one index; composite keys keep their column order. Parts
// are for display (expressions and " DESC"), Columns only plain identifiers.
type IndexInfo struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Unique    bool     `json:"unique"`
	Primary   bool     `json:"primary"`
	Columns   []string `json:"columns"`
	Method    string   `json:"method,omitempty"`
	Parts     []string `json:"parts,omitempty"`
	Predicate string   `json:"predicate,omitempty"`
}

// ForeignKeyInfo describes one constraint; composite keys keep catalog order.
type ForeignKeyInfo struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
	OnDelete   string   `json:"onDelete"`
	OnUpdate   string   `json:"onUpdate"`
}

// TableStructure backs the object tab's structure page. CreateTable is rendered
// from the same rows the UI shows, so what the user reads is what they copy.
type TableStructure struct {
	Columns        []ColumnInfo     `json:"columns"`
	Indexes        []IndexInfo      `json:"indexes"`
	ForeignKeys    []ForeignKeyInfo `json:"foreignKeys"`
	Triggers       []TriggerInfo    `json:"triggers"`
	Checks         []CheckInfo      `json:"checks"`
	Partitions     []PartitionInfo  `json:"partitions"`
	ViewDefinition string           `json:"viewDefinition,omitempty"`
	CreateTable    string           `json:"createTable"`
}

// PartitionInfo is one partition: engine label, boundary text, approximate row
// count (-1 when unknown).
type PartitionInfo struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
	Rows  int64  `json:"rows"`
}

// EnumTypeInfo is one user-defined enum type and its labels in declaration order.
type EnumTypeInfo struct {
	Name   string   `json:"name"`
	Labels []string `json:"labels"`
}

// CheckInfo is one CHECK constraint as the structure page shows it.
type CheckInfo struct {
	Name       string `json:"name"`
	Expression string `json:"expression"`
}

// RoutineInfo is one stored function or procedure.
type RoutineInfo struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // FUNCTION | PROCEDURE
}

// TriggerInfo is one catalog trigger.
type TriggerInfo struct {
	Name    string `json:"name"`
	Timing  string `json:"timing"`
	Event   string `json:"event"`
	Enabled string `json:"enabled"`
}

// ColumnsToGrid converts catalog columns into the grid-facing shape, which is
// what paging and filters consume. It is deliberately lossless for the fields
// those packages need (name/type/PK).
func ColumnsToGrid(in []ColumnInfo) []gridmodel.Column {
	out := make([]gridmodel.Column, 0, len(in))
	for _, c := range in {
		out = append(out, gridmodel.Column{
			Name:         c.Name,
			Type:         c.Type,
			Nullable:     c.Nullable,
			IsPrimaryKey: c.IsPrimaryKey,
			Table:        c.Table,
		})
	}
	return out
}

// FromKernelColumns adapts dbcore catalog columns to the SDK shape. Default is
// a *string in the kernel; it becomes an omitempty string here.
func FromKernelColumns(in []dscore.ColumnInfo) []ColumnInfo {
	out := make([]ColumnInfo, 0, len(in))
	for _, c := range in {
		col := ColumnInfo{
			Name:         c.Name,
			Type:         c.Type,
			Nullable:     c.Nullable,
			IsPrimaryKey: c.IsPrimaryKey,
			Comment:      c.Comment,
			Table:        c.Table,
		}
		if c.Default != nil {
			col.DefaultValue = *c.Default
		}
		out = append(out, col)
	}
	return out
}

// FromKernelTables adapts dbcore table metadata to the SDK shape.
func FromKernelTables(in []dscore.TableInfo) []TableInfo {
	out := make([]TableInfo, 0, len(in))
	for _, t := range in {
		out = append(out, TableInfo{Name: t.Name, Schema: t.Schema, Type: t.Type, Comment: t.Comment})
	}
	return out
}

// ReadStructure is out of scope for the SDK (ADR-004), not a pending TODO.
// The catalog walk needs triggers/checks/partitions/viewDDL and engine-specific
// type/default/DDL reconstruction, none of which dbcore.SQLDriver exposes; the
// product adapter owns that logic (TableProGo/catalog.go GetTableStructure).
// Revisit only via a new ADR when the kernel gains those capabilities.
func ReadStructure(driver dscore.SQLDriver, schema, table string) (TableStructure, error) {
	return TableStructure{}, sdkerror.ErrNotImplemented
}
