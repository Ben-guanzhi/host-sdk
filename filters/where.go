package filters

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Ben-guanzhi/dbcore/sqltext"
	"github.com/Ben-guanzhi/host-sdk/catalog"
	"github.com/Ben-guanzhi/host-sdk/changes"
)

// Where renders the bar's conditions for table. Columns are matched against the
// catalog case-insensitively, so only names the table actually has reach a
// statement. Conditions are ANDed: the bar narrows the page, and a row has to
// satisfy every condition on it.
//
// This is the lifted form of TableProGo internal/filters.Where. Every dialect
// decision is delegated to dbcore/sqltext; no engine knowledge lives here.
func Where(dbType, table string, columns []catalog.ColumnInfo, conditions []Condition) (string, error) {
	if len(conditions) == 0 {
		return "", nil
	}
	matched, err := MatchColumns(columns, conditions)
	if err != nil {
		return "", fmt.Errorf("%s is not a column of %s", err, table)
	}
	byLower := make(map[string]catalog.ColumnInfo, len(matched))
	for _, col := range matched {
		byLower[strings.ToLower(col.Name)] = col
	}

	rendered := make([]string, 0, len(conditions))
	for _, filter := range conditions {
		col := byLower[strings.ToLower(strings.TrimSpace(filter.Column))]
		quoted, err := sqltext.QuoteIdent(dbType, col.Name)
		if err != nil {
			return "", err
		}
		condition, err := render(dbType, col.Type, quoted, filter)
		if err != nil {
			return "", fmt.Errorf("%s: %w", col.Name, err)
		}
		rendered = append(rendered, condition)
	}
	return " WHERE " + strings.Join(rendered, " AND "), nil
}

// render builds one condition. colType decides whether a typed value is a
// number or a string; the dialect spelling comes only from sqltext.
func render(dbType, colType, quoted string, f Condition) (string, error) {
	switch f.Op {
	case IsNull:
		return quoted + " IS NULL", nil
	case NotNull:
		return quoted + " IS NOT NULL", nil
	case Contains:
		if sqltext.NewColumnType(colType).IsNumeric() {
			return "", fmt.Errorf("“包含”不适用于 %s 列，改用等于或大小比较", colType)
		}
		if sqltext.Normalize(dbType) == sqltext.SQLServer {
			// T-SQL LIKE has no ESCAPE clause; bracket classes are its only
			// wildcard escape. Pattern helpers stay in this package (no kernel
			// dependency on UI), but the quoting is sqltext's.
			return quoted + " LIKE " + sqltext.QuotedLiteral(dbType, containsPatternMssql(f.Value)), nil
		}
		return quoted + " LIKE " + sqltext.QuotedLiteral(dbType, ContainsPattern(f.Value)) +
			" ESCAPE " + sqltext.QuotedLiteral(dbType, likeEscape), nil
	case Eq, Ne, GT, GTE, LT, LTE:
	default:
		return "", fmt.Errorf("unknown filter operator %q", f.Op)
	}

	literal, err := valueLiteral(dbType, colType, f.Value)
	if err != nil {
		return "", err
	}
	if literal == "NULL" {
		switch f.Op {
		case Eq:
			return quoted + " IS NULL", nil
		case Ne:
			return quoted + " IS NOT NULL", nil
		}
		return "", fmt.Errorf("这个比较需要一个值，否则不会匹配任何行")
	}
	return quoted + " " + comparison(f.Op) + " " + literal, nil
}

// containsPatternMssql is ContainsPattern for T-SQL: bracket character classes
// replace the dialect-generic "/" escape because T-SQL LIKE has no ESCAPE.
func containsPatternMssql(value string) string {
	escaped := strings.NewReplacer("[", "[[]", "%", "[%]", "_", "[_]").Replace(value)
	return "%" + escaped + "%"
}

func comparison(op string) string {
	switch op {
	case Ne:
		return "<>"
	case GT:
		return ">"
	case GTE:
		return ">="
	case LT:
		return "<"
	case LTE:
		return "<="
	}
	return "="
}

func valueLiteral(dbType, colType, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if sqltext.NewColumnType(colType).IsNumeric() {
		if trimmed == "" {
			return "NULL", nil
		}
		if literal, exact := changes.ExactNumberLiteral(trimmed); exact {
			return literal, nil
		}
		if _, err := strconv.ParseFloat(trimmed, 64); err != nil {
			return "", fmt.Errorf("%q 不是数字", value)
		}
		if !isSQLNumberShape(trimmed) {
			return "", fmt.Errorf("%q 不是数字", value)
		}
		return trimmed, nil
	}
	if strings.ContainsRune(value, 0) {
		return "", fmt.Errorf("a value cannot contain NUL")
	}
	return sqltext.QuotedLiteral(dbType, value), nil
}

func isSQLNumberShape(text string) bool {
	hasDigit := false
	for _, c := range text {
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '+' || c == '-' || c == '.' || c == 'e' || c == 'E':
		default:
			return false
		}
	}
	return hasDigit
}
