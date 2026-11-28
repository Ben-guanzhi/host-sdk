// Package pool keeps one database/sql pool per database.
//
// PostgreSQL cannot see other databases over an existing connection, and MySQL
// and SQL Server resolve unqualified names against the session's own database,
// so a statement aimed at another database needs a session of its own. Opening
// one per request would pay a handshake each time, so each database gets a
// cached pool; browsing a server with hundreds of databases must not accumulate
// them, so the least-recently-used one is fenced off and closed once it drains.
//
// Migration status: SKELETON with the cache policy implemented. The package
// owns only the LRU/admission policy; how a pool is actually opened stays with
// the caller (it knows the engine, DSN and tunnel). Eviction is reported to a
// product-supplied Sink so the product can fence/close the *sql.DB with its own
// grace period — that part is NOT YET IMPLEMENTED here.
package pool

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

const (
	// DefaultMax is how many per-database pools one connection keeps live.
	DefaultMax = 32
	// CloseGrace bounds how long an evicted pool waits for its in-flight
	// statements before it is closed anyway. The product's Sink owns this.
	CloseGrace = 30 * time.Second
)

// Opener opens a pool for one database. It is called with the database name the
// caller asked for and must return a connected pool.
type Opener func(database string) (*sql.DB, error)

// Sink receives pools fenced off by the LRU policy. The product's sink decides
// when to actually Close (typically after in-flight statements drain, bounded
// by CloseGrace); if nil, evicted pools are closed immediately as a safe default.
type Sink interface {
	Retire(database string, db *sql.DB)
}

// Set is the cache for one connection. The zero value is not usable; call New.
type Set struct {
	mu       sync.Mutex
	open     Opener
	sink     Sink
	max      int
	pools    map[string]*sql.DB
	order    []string // least-recently-used first
	dialing  map[string]*dialCall
	closeSeq int
}

type dialCall struct {
	done chan struct{}
	db   *sql.DB
	err  error
}

// New returns a cache that opens pools through open, keeps at most max of them
// (0 means DefaultMax), and hands evicted pools to sink (may be nil).
func New(open Opener, max int, sink Sink) *Set {
	if max <= 0 {
		max = DefaultMax
	}
	return &Set{
		open: open, sink: sink, max: max,
		pools:   make(map[string]*sql.DB),
		dialing: make(map[string]*dialCall),
	}
}

// Get returns the pool for database, opening it on first use. Errors from the
// opener are returned unchanged so the caller can add its own context.
func (s *Set) Get(database string) (*sql.DB, error) {
	return s.GetContext(context.Background(), database)
}

// GetContext is the cancellation-aware form. The dial runs outside the lock:
// a slow opener must not queue every other database's Get behind it. Same-
// database callers share the in-flight dial instead of racing their own.
func (s *Set) GetContext(ctx context.Context, database string) (*sql.DB, error) {
	s.mu.Lock()
	if db, ok := s.pools[database]; ok {
		s.touchLocked(database)
		s.mu.Unlock()
		return db, nil
	}
	if s.open == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("pool: no opener configured")
	}
	if call, ok := s.dialing[database]; ok {
		s.mu.Unlock()
		select {
		case <-call.done:
			return call.db, call.err
		case <-ctx.Done():
			return nil, fmt.Errorf("pool: %w", ctx.Err())
		}
	}
	call := &dialCall{done: make(chan struct{})}
	s.dialing[database] = call
	opener := s.open
	dialSeq := s.closeSeq
	s.mu.Unlock()

	var db *sql.DB
	var err error
	done := make(chan struct{})
	go func() {
		db, err = opener(database)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.dialing, database)
		call.db, call.err = nil, fmt.Errorf("pool: %w", ctx.Err())
		close(call.done)
		s.mu.Unlock()
		return nil, fmt.Errorf("pool: %w", ctx.Err())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dialing, database)
	if s.closeSeq != dialSeq {
		call.db, call.err = nil, fmt.Errorf("pool: closed during dial")
		close(call.done)
		if db != nil {
			_ = db.Close()
		}
		return nil, fmt.Errorf("pool: closed during dial")
	}
	if err == nil {
		for len(s.pools) >= s.max {
			s.evictOldestLocked()
		}
		s.pools[database] = db
		s.order = append(s.order, database)
	}
	call.db, call.err = db, err
	close(call.done)
	return db, err
}

// Len reports how many pools are cached (tests and diagnostics).
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pools)
}

// Order returns the cache keys from least- to most-recently-used (diagnostics).
func (s *Set) Order() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

// Close closes every cached pool and invalidates any dial in flight. A fresh
// Get after Close works (it picks up the new sequence).
func (s *Set) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeSeq++
	for name, db := range s.pools {
		s.retireLocked(name, db)
		delete(s.pools, name)
	}
	s.order = nil
}

func (s *Set) touchLocked(database string) {
	for i, name := range s.order {
		if name == database {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.order = append(s.order, database)
}

// evictOldestLocked fences off the least-recently-used pool and hands it to the
// sink. Callers hold mu. Implementations that drain in-flight statements are
// the product's responsibility (NOT YET IMPLEMENTED here).
func (s *Set) evictOldestLocked() {
	if len(s.order) == 0 {
		return
	}
	oldest := s.order[0]
	s.order = s.order[1:]
	db, ok := s.pools[oldest]
	if !ok {
		return
	}
	delete(s.pools, oldest)
	s.retireLocked(oldest, db)
}

func (s *Set) retireLocked(database string, db *sql.DB) {
	if s.sink != nil {
		s.sink.Retire(database, db)
		return
	}
	_ = db.Close()
}

// EvictNow is the explicit admission gate used before opening a new pool in the
// full migration; it returns ErrNotImplemented here because global admission
// control across all Sets is NOT YET IMPLEMENTED in this skeleton.
func EvictNow() error {
	return fmt.Errorf("%w: pool global admission control", sdkerror.ErrNotImplemented)
}
