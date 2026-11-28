package catalogsnap

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeSource struct {
	mu       sync.Mutex
	gen      uint64
	dbs      []string
	hits     map[string][]Match
	err      error
	searches int
}

func (s *fakeSource) Generation(string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}
func (s *fakeSource) Databases(string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return append([]string(nil), s.dbs...), nil
}
func (s *fakeSource) Search(_, database, _ string, _ int) ([]Match, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searches++
	return append([]Match(nil), s.hits[database]...), nil
}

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

func TestCacheRebuildsOnGenerationMove(t *testing.T) {
	src := &fakeSource{
		dbs:  []string{"b", "a"},
		hits: map[string][]Match{"a": {{Database: "a", Lower: "t1"}}, "b": {{Database: "b", Lower: "t2"}}},
	}
	var c Cache
	rows, ok := c.Rows(src, "conn", Limits{})
	if !ok || len(rows) != 2 {
		t.Fatalf("first Rows = %+v, %v", rows, ok)
	}
	if c.Walks() != 1 {
		t.Fatalf("walks = %d, want 1", c.Walks())
	}
	// Same generation: served from memory, no new walk.
	if _, ok := c.Rows(src, "conn", Limits{}); !ok || c.Walks() != 1 {
		t.Fatalf("cached Rows did not reuse snapshot: walks=%d", c.Walks())
	}
	// Generation moved: one new walk.
	src.mu.Lock()
	src.gen++
	src.mu.Unlock()
	if _, ok := c.Rows(src, "conn", Limits{}); !ok || c.Walks() != 2 {
		t.Fatalf("generation move did not rebuild: walks=%d", c.Walks())
	}
}

func TestCacheSnapshotUnusableOnWalkError(t *testing.T) {
	src := &fakeSource{err: errors.New("catalog down")}
	var c Cache
	if _, err := c.Snapshot(src, "conn", Limits{}); !errors.Is(err, ErrUnusable) {
		t.Fatalf("Snapshot error = %v, want ErrUnusable", err)
	}
}

func TestCacheLimitsAndTTL(t *testing.T) {
	src := &fakeSource{
		dbs:  []string{"a", "b"},
		hits: map[string][]Match{"a": {{Database: "a", Lower: "t1"}}, "b": {{Database: "b", Lower: "t2"}}},
	}
	var c Cache
	if _, ok := c.Rows(src, "conn", Limits{Databases: 1}); ok {
		t.Error("a truncated database list must be unusable")
	}
	if _, ok := c.Rows(src, "conn", Limits{Total: 1}); ok {
		t.Error("a total cap must make the snapshot unusable")
	}
	// TTL: a snapshot older than TTL rebuilds without a generation move.
	var ttlCache Cache
	ttlCache.Rows(src, "conn", Limits{TTL: time.Nanosecond})
	time.Sleep(2 * time.Millisecond)
	ttlCache.Rows(src, "conn", Limits{TTL: time.Nanosecond})
	if ttlCache.Walks() != 2 {
		t.Fatalf("TTL did not force rebuild: walks=%d", ttlCache.Walks())
	}
}

func TestConcurrentRowsShareOneWalk(t *testing.T) {
	src := &fakeSource{
		dbs:  []string{"a"},
		hits: map[string][]Match{"a": {{Database: "a", Lower: "t1"}}},
	}
	var c Cache
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := c.Rows(src, "conn", Limits{Concurrency: 2}); !ok {
				t.Error("Rows returned unusable")
			}
		}()
	}
	wg.Wait()
	if c.Walks() != 1 {
		t.Fatalf("concurrent Rows walked %d times, want 1", c.Walks())
	}
}
