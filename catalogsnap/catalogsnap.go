// Package catalogsnap caches one connection's whole object list for quick-open.
//
// Walking a catalog costs one round trip per database, and the quick-open box
// rebuilds its answer on every keystroke, so the walk is cached against a
// generation counter: a statement that could have changed a catalog bumps the
// generation, and until the next bump every keystroke is answered from memory.
//
// Migration status: SKELETON. The neutral surface (Match, Limits, Source) is
// lifted faithfully. The generation/TTL/TTL-aware cache policy (Rows, Walks,
// Invalidate) is NOT YET IMPLEMENTED and returns ErrNotImplemented; product
// adapters currently keep their own cache until the migration PR lands.
package catalogsnap

import (
	"sort"
	"time"

	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

// Match is one catalog hit for the quick-open box: enough to address the object
// the way the rest of the application does, plus what it is.
type Match struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	Lower    string `json:"-"` // pre-lowered table name, so a keystroke does not re-fold
	Type     string `json:"type"`
}

// Limits bound how much of a catalog the cache will hold. A database at its
// per-database limit is treated as too large to keep in memory: that connection
// answers the old way, one live LIKE per keystroke.
type Limits struct {
	PerDatabase int
	Total       int
	Databases   int
	Concurrency int
	TTL         time.Duration
}

// Source supplies what the cache cannot know: the current generation, the
// database list of one connection, and the catalog search of one database.
type Source interface {
	Generation(connID string) uint64
	Databases(connID string) ([]string, error)
	Search(connID, database, fragment string, limit int) ([]Match, error)
}

// SortMatches orders matches by database, schema, then lower-cased table, which
// is the portable ordering used by the snapshot builder.
func SortMatches(rows []Match) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Database != rows[j].Database {
			return rows[i].Database < rows[j].Database
		}
		if rows[i].Schema != rows[j].Schema {
			return rows[i].Schema < rows[j].Schema
		}
		return rows[i].Lower < rows[j].Lower
	})
}

// Cache is one connection's object list, rebuilt when the generation moves.
// Its zero value is NOT YET IMPLEMENTED: Rows returns ErrNotImplemented until
// the walk/dedupe/generation policy is lifted from TableProGo internal.
type Cache struct{}

// Rows returns the cached list and whether it is usable.
// NOT YET IMPLEMENTED.
func (c *Cache) Rows(src Source, connID string, limits Limits) ([]Match, bool) {
	return nil, false
}

// Walks reports how many times the catalog was actually read.
// NOT YET IMPLEMENTED.
func (c *Cache) Walks() int { return 0 }

// Invalidate drops the cache, for a connection that was reconnected.
// NOT YET IMPLEMENTED.
func (c *Cache) Invalidate() {}

// Snapshot is the error-returning form of Rows. It exists so callers can detect
// the stub with errors.Is(err, ErrNotImplemented) instead of guessing from the
// (nil, false) of Rows.
// NOT YET IMPLEMENTED.
func (c *Cache) Snapshot(src Source, connID string, limits Limits) ([]Match, error) {
	return nil, sdkerror.ErrNotImplemented
}

// ErrNotImplemented is exported for callers that want to detect the stub
// without importing the SDK's internal sentinel package.
var ErrNotImplemented = sdkerror.ErrNotImplemented
