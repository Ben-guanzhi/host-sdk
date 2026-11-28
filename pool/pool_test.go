package pool

import (
	"database/sql"
	"testing"
)

// recordingSink keeps the databases the policy evicted.
type recordingSink struct {
	retired []string
}

func (s *recordingSink) Retire(database string, _ *sql.DB) {
	s.retired = append(s.retired, database)
}

// No real connection: the opener returns nil without error. The cache policy
// only stores/evicts pointers and the sink records names, so no database is
// needed. A nil sink is avoided because it would Close the fake pool.
func TestSetEvictsLeastRecentlyUsed(t *testing.T) {
	sink := &recordingSink{}
	s := New(func(name string) (*sql.DB, error) { return nil, nil }, 2, sink)
	defer s.Close()

	for _, name := range []string{"a", "b"} {
		if _, err := s.Get(name); err != nil {
			t.Fatal(err)
		}
	}
	// Touch "a" so "b" becomes the least-recently-used.
	if _, err := s.Get("a"); err != nil {
		t.Fatal(err)
	}
	if got := s.Order(); len(got) != 2 || got[0] != "b" || got[1] != "a" {
		t.Fatalf("order = %v, want [b a]", got)
	}
	// Opening "c" must evict "b", not "a".
	if _, err := s.Get("c"); err != nil {
		t.Fatal(err)
	}
	if len(sink.retired) != 1 || sink.retired[0] != "b" {
		t.Fatalf("retired = %v, want [b]", sink.retired)
	}
	if got := s.Order(); len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("order = %v, want [a c]", got)
	}
	if s.Len() != 2 {
		t.Fatalf("Len = %d, want 2", s.Len())
	}
}

func TestGetReturnsCachedPool(t *testing.T) {
	s := New(func(name string) (*sql.DB, error) { return nil, nil }, 1, &recordingSink{})
	defer s.Close()
	first, err := s.Get("db")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Get("db")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Error("second Get opened a new pool instead of reusing the cached one")
	}
}
