// Package changes rebuilds the grid's queued edits into SQL statements.
//
// Nothing the client sends is SQL: the rows carry the values the user typed and
// the row exactly as the grid read it; statements are rendered here from the
// table's own catalog rows. That is what keeps a request from smuggling a
// statement through the grid, and why preview and apply come from one function.
//
// Migration status: PARTIAL SKELETON. The neutral shapes (CellEdit, RowChange,
// ChangeSet, Statement) and the pure literal helpers are lifted faithfully and
// delegate literal quoting to dbcore/sqltext. Build/BuildPlan/BuildUpdates — the
// row-position-aware statement renderer — are NOT YET IMPLEMENTED: they return
// ErrNotImplemented until their own migration PR, so no half-checked SQL is
// ever emitted.
package changes

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Ben-guanzhi/dbcore/sqltext"
	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

// CellEdit is one value typed into the result grid. The column is named as the
// result named it, so the builder can tell an alias from a real field.
type CellEdit struct {
	Column string      `json:"column"`
	Value  interface{} `json:"value"`
}

// How a queued row touches the table. An edited cell is the default, so a
// client that says nothing means an UPDATE.
const (
	KindUpdate = ""
	KindInsert = "insert"
	KindDelete = "delete"
)

// RowChange carries the row exactly as the grid read it, which is how the key
// columns are picked out without the client having to know which they are.
type RowChange struct {
	Kind     string        `json:"kind,omitempty"`
	Original []interface{} `json:"original"`
	Edits    []CellEdit    `json:"edits"`
}

// ChangeSet describes the edits made to one table.
type ChangeSet struct {
	ConnID   string      `json:"connId"`
	Database string      `json:"database"`
	Schema   string      `json:"schema"`
	Table    string      `json:"table"`
	Columns  []string    `json:"columns"`
	Changes  []RowChange `json:"changes"`
}

// Statement is one rendered write plus the metadata an apply path needs. Where
// is the key predicate of an UPDATE/DELETE, empty for an INSERT.
type Statement struct {
	SQL   string
	Kind  string
	Table string
	Where string
}

// ValueLiteral turns what the grid holds into a literal for its column. The
// declared type decides whether text is a number, which is what lets a cleared
// numeric cell mean NULL instead of zero.
func ValueLiteral(dbType, colType string, value interface{}) (string, error) {
	return NumericColumnLiteral(dbType, sqltext.TypeIsNumeric(colType), value)
}

// NumericColumnLiteral is ValueLiteral with the numeric-column verdict hoisted.
func NumericColumnLiteral(dbType string, numeric bool, value interface{}) (string, error) {
	switch v := value.(type) {
	case nil:
		return "NULL", nil
	case bool:
		if v {
			return "1", nil
		}
		return "0", nil
	case float64:
		return NumberLiteral(v), nil
	case int:
		return strconv.FormatInt(int64(v), 10), nil
	case int8:
		return strconv.FormatInt(int64(v), 10), nil
	case int16:
		return strconv.FormatInt(int64(v), 10), nil
	case int32:
		return strconv.FormatInt(int64(v), 10), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case uint:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint64:
		return strconv.FormatUint(v, 10), nil
	case string:
		if numeric {
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				return "NULL", nil
			}
			if literal, exact := ExactNumberLiteral(trimmed); exact {
				return literal, nil
			}
			number, err := strconv.ParseFloat(trimmed, 64)
			if err != nil {
				return "", fmt.Errorf("%q is not a valid number", v)
			}
			return NumberLiteral(number), nil
		}
		if strings.ContainsRune(v, 0) {
			return "", fmt.Errorf("a value cannot contain NUL")
		}
		return sqltext.QuotedLiteral(dbType, v), nil
	}
	return "", fmt.Errorf("unsupported value of type %T", value)
}

// Predicate renders one "column = value" test, with NULL compared the only way
// SQL allows.
func Predicate(dbType, colType, quotedColumn string, value interface{}) (string, error) {
	literal, err := ValueLiteral(dbType, colType, value)
	if err != nil {
		return "", err
	}
	if literal == "NULL" {
		return quotedColumn + " IS NULL", nil
	}
	return quotedColumn + " = " + literal, nil
}

// NumberLiteral renders a float as a plain number (no scientific notation),
// which is what every engine accepts as a numeric literal.
func NumberLiteral(value float64) string {
	if math.Trunc(value) == value && math.Abs(value) < 1e15 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// ExactNumberLiteral renders text that denotes a plain number and reports
// whether it recognised that shape. Digits past 64 bits keep their exact text
// instead of being rounded through a float.
func ExactNumberLiteral(text string) (string, bool) {
	body := strings.TrimPrefix(text, "+")
	digits := strings.TrimPrefix(body, "-")
	if digits == "" {
		return "", false
	}
	if dot := strings.IndexByte(digits, '.'); dot >= 0 {
		if dot == 0 || dot == len(digits)-1 || !allDigits(digits[:dot]) || !allDigits(digits[dot+1:]) {
			return "", false
		}
		return body, true
	}
	if !allDigits(digits) {
		return "", false
	}
	if number, err := strconv.ParseInt(text, 10, 64); err == nil {
		return strconv.FormatInt(number, 10), true
	}
	if !strings.HasPrefix(body, "-") {
		if number, err := strconv.ParseUint(digits, 10, 64); err == nil {
			return strconv.FormatUint(number, 10), true
		}
	}
	return body, true
}

func allDigits(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

// Build is the pure half of the work: given the result shape and the table's
// column types, render the whole queued batch.
//
// NOT YET IMPLEMENTED in this skeleton. It returns ErrNotImplemented rather
// than emitting unverified SQL; the migration PR will copy the row-position
// context and update/insert/delete builders over from TableProGo internal.
func Build(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]string, error) {
	return nil, notImplemented("Build")
}

// BuildPlan is Build with per-statement metadata kept (SQL, kind, key predicate).
// NOT YET IMPLEMENTED.
func BuildPlan(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]Statement, error) {
	return nil, notImplemented("BuildPlan")
}

// BuildUpdates is Build narrowed to a queue of edited cells.
// NOT YET IMPLEMENTED.
func BuildUpdates(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]string, error) {
	return nil, notImplemented("BuildUpdates")
}

func notImplemented(fn string) error {
	return fmt.Errorf("%w: changes.%s", sdkerror.ErrNotImplemented, fn)
}
