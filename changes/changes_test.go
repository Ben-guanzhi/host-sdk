package changes

import (
	"errors"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

func TestExactNumberLiteralKeepsBigDigits(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"9007199254740993", "9007199254740993", true},
		{"123456789012345678.90", "123456789012345678.90", true},
		{"+42", "42", true},
		{"-7", "-7", true},
		{".5", "", false},
		{"1.", "", false},
		{"1e3", "", false},
		{"0x10", "", false},
	}
	for _, tc := range tests {
		got, ok := ExactNumberLiteral(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ExactNumberLiteral(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestValueLiteralNumericEmptyMeansNull(t *testing.T) {
	for _, colType := range []string{"BIGINT", "DECIMAL(20,2)", "DOUBLE"} {
		got, err := ValueLiteral("postgres", colType, "   ")
		if err != nil {
			t.Fatal(err)
		}
		if got != "NULL" {
			t.Errorf("ValueLiteral(%q, empty) = %q, want NULL", colType, got)
		}
	}
	got, err := ValueLiteral("postgres", "VARCHAR(20)", "o'brien")
	if err != nil {
		t.Fatal(err)
	}
	if want := "'o''brien'"; got != want {
		t.Errorf("text literal = %q, want %q", got, want)
	}
}

func TestBuildIsMarkedNotImplemented(t *testing.T) {
	_, err := Build("postgres", "t", []string{"id"}, nil, nil, []RowChange{{}})
	if !errors.Is(err, sdkerror.ErrNotImplemented) {
		t.Fatalf("Build error = %v, want ErrNotImplemented", err)
	}
}
