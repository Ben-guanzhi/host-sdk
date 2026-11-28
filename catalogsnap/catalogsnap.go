// Package catalogsnap caches one connection's whole object list for quick-open.
//
// Walking a catalog costs one round trip per database, and the quick-open box
// rebuilds its answer on every keystroke, so the walk is cached against a
// generation counter: a statement that could have changed a catalog bumps the
// generation, and until the next bump every keystroke is answered from memory.
//
// Migration status: IMPLEMENTED. The cache policy (generation/TTL walk,
// concurrent joins, limits) is in cache.go; reading the catalog stays behind
// Source, which the product implements with its own driver and pool handling.
package catalogsnap

import (
	"errors"
	"sort"
	"time"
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

// ErrUnusable is returned by Snapshot when the snapshot cannot be trusted:
// the catalog walk failed or the result hit a limit, so the caller must answer
// from the server instead of a partial cache.
var ErrUnusable = errors.New("catalogsnap: snapshot unusable, answer from the server")
