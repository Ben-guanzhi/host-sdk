package catalogsnap

import (
	"sort"
	"sync"
	"time"
)

// Cache is one connection's object list, rebuilt when the generation moves.
// Its zero value is usable.
type Cache struct {
	mu      sync.Mutex
	built   bool
	gen     uint64
	rows    []Match
	ok      bool
	walks   int
	builtAt time.Time
	// building is non-nil while a walk is in flight. Joiners wait on it instead
	// of holding the cache lock across the slow multi-database walk.
	building chan struct{}
}

// Rows returns the cached list and whether it is usable. Concurrent callers
// join the walk in flight rather than queueing behind the cache lock. When
// limits.TTL > 0, a snapshot older than TTL is rebuilt even if the generation
// did not move (the server schema can change independently of client DDL).
func (c *Cache) Rows(src Source, connID string, limits Limits) ([]Match, bool) {
	c.mu.Lock()
	gen := src.Generation(connID)
	if c.built && c.gen == gen {
		if limits.TTL > 0 && !c.builtAt.IsZero() && time.Since(c.builtAt) >= limits.TTL {
			c.built = false
		} else {
			rows, ok := c.rows, c.ok
			c.mu.Unlock()
			return rows, ok
		}
	}
	if c.building != nil {
		building := c.building
		c.mu.Unlock()
		<-building
		return c.Rows(src, connID, limits)
	}
	c.building = make(chan struct{})
	c.walks++
	c.built = true
	c.gen = gen
	c.builtAt = time.Now()
	building := c.building
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.building = nil
		c.mu.Unlock()
		close(building)
	}()

	c.mu.Lock()
	c.rows, c.ok = walk(src, connID, gen, limits)
	rows, ok := c.rows, c.ok
	c.mu.Unlock()
	return rows, ok
}

// Walks reports how many times the catalog was actually read.
func (c *Cache) Walks() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.walks
}

// Invalidate drops the cache, for a connection that was reconnected.
func (c *Cache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.built = false
	c.rows = nil
	c.ok = false
}

// Snapshot is the error-returning form of Rows, so callers can tell a usable
// snapshot from a fallback without guessing.
func (c *Cache) Snapshot(src Source, connID string, limits Limits) ([]Match, error) {
	rows, ok := c.Rows(src, connID, limits)
	if !ok {
		return nil, ErrUnusable
	}
	return rows, nil
}

// walk reads the connection's catalog once. A failure anywhere makes the whole
// snapshot unusable: a partial list would silently hide objects.
func walk(src Source, connID string, _ uint64, limits Limits) ([]Match, bool) {
	databases, err := src.Databases(connID)
	if err != nil {
		return nil, false
	}
	sort.Strings(databases)
	if limits.Databases > 0 && len(databases) > limits.Databases {
		return nil, false
	}

	type slot struct {
		hits []Match
		err  error
	}
	slots := make([]slot, len(databases))
	workers := limits.Concurrency
	if workers <= 1 {
		for i, database := range databases {
			slots[i].hits, slots[i].err = src.Search(connID, database, "", limits.PerDatabase)
		}
	} else {
		if workers > len(databases) {
			workers = len(databases)
		}
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i := range databases {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				slots[i].hits, slots[i].err = src.Search(connID, databases[i], "", limits.PerDatabase)
			}(i)
		}
		wg.Wait()
	}

	rows := make([]Match, 0, len(databases))
	for i := range databases {
		if slots[i].err != nil {
			return nil, false
		}
		if limits.PerDatabase > 0 && len(slots[i].hits) >= limits.PerDatabase {
			return nil, false
		}
		rows = append(rows, slots[i].hits...)
	}
	if limits.Total > 0 && len(rows) > limits.Total {
		return nil, false
	}
	return rows, true
}
