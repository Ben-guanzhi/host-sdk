// Package filters renders the data page's filter bar into a WHERE clause.
//
// The bar can name a column but never write SQL: the clause is rebuilt here
// from catalog rows, the same way an update is, which is what lets a filtered
// page still be edited and written back to the rows it shows.
//
// Migration status: IMPLEMENTED. The neutral surface and SQL rendering (Where)
// live here; every dialect decision is delegated to dbcore/sqltext. No engine
// knowledge and no product types are present.
package filters

import (
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/catalog"
)

// Condition is one condition of the filter bar: a column, how it is compared,
// and what it is compared with.
type Condition struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  string `json:"value"`
}

// The comparisons the bar offers. Anything else is refused rather than guessed.
const (
	Eq       = "eq"
	Ne       = "ne"
	GT       = "gt"
	GTE      = "gte"
	LT       = "lt"
	LTE      = "lte"
	Contains = "contains"
	IsNull   = "null"
	NotNull  = "notNull"
)

// likeEscape is the dialect-generic ESCAPE character of a contains test.
const likeEscape = "/"

// ValidOp reports whether op is one of the bar's comparisons.
func ValidOp(op string) bool {
	switch op {
	case Eq, Ne, GT, GTE, LT, LTE, Contains, IsNull, NotNull:
		return true
	}
	return false
}

// MatchColumns resolves bar conditions against the catalog case-insensitively,
// so only names the table actually has can reach a statement. It returns an
// error for an unknown column; conditions with no value still match here.
func MatchColumns(columns []catalog.ColumnInfo, conditions []Condition) ([]catalog.ColumnInfo, error) {
	byName := make(map[string]catalog.ColumnInfo, len(columns))
	for _, col := range columns {
		byName[strings.ToLower(col.Name)] = col
	}
	matched := make([]catalog.ColumnInfo, 0, len(conditions))
	for _, f := range conditions {
		col, ok := byName[strings.ToLower(strings.TrimSpace(f.Column))]
		if !ok {
			return nil, fmt.Errorf("%s is not a column of the table", f.Column)
		}
		matched = append(matched, col)
	}
	return matched, nil
}

// ContainsPattern turns what the user typed into a LIKE pattern: characters
// that would otherwise be wildcards are escaped first, so "100%" searches for
// the text "100%" rather than everything. Callers that render SQL should pass
// this through dbcore/sqltext.QuotedLiteral and append " ESCAPE '/'".
func ContainsPattern(value string) string {
	escaped := strings.NewReplacer(
		likeEscape, likeEscape+likeEscape,
		"%", likeEscape+"%",
		"_", likeEscape+"_",
	).Replace(value)
	return "%" + escaped + "%"
}

// Where is implemented in where.go: it validates columns against the catalog,
// quotes identifiers and literals via dbcore/sqltext, and expands
// contains/is-null by dialect. No engine knowledge lives in this package.
