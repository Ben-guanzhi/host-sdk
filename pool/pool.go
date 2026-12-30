// Package pool keeps one database/sql pool per database.
//
// PostgreSQL cannot see other databases over an existing connection, and MySQL
// and SQL Server resolve unqualified names against the session's own database,
// so a statement aimed at another database needs a session of its own. Opening
// one per request would pay a handshake each time, so each database gets a
// cached pool; browsing a server with hundreds of databases must not accumulate
// them, so the least-recently-used one is fenced off and closed once it drains.
//
// Migration status: cache policy, global admission and drain are implemented.
// The package owns only policy; how a pool is opened stays with the caller (it
// knows the engine, DSN and tunnel). Eviction is reported to a product-supplied
// Sink so the product can fence/close the *sql.DB with its own grace period;
// when no Sink is supplied the pool is closed immediately as a safe default.
package pool

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sync"
	"time"
)

const (
	// DefaultMax is how many per-database pools one connection keeps live.
	DefaultMax = 32
	// CloseGrace bounds how long an evicted pool waits for its in-flight
	// statements before it is closed anyway. The product's Sink owns this;
	// the no-Sink default uses it too.
	CloseGrace = 30 * time.Second
	closeTick  = 200 * time.Millisecond
)

// GlobalMaxPools bounds the total number of open pools across all Sets.
// Without it, N connections × 32 pools × 10 connections per pool could exhaust
// the server's connection limit. Tests may lower it to exercise the gate.
var GlobalMaxPools = 128

// GlobalGateTimeout bounds how long a Set waits at the admission gate after
// evicting its oldest pool. Eviction closes asynchronously, so a Set with no
// pools to evict must fail rather than spin forever.
var GlobalGateTimeout = CloseGrace + 5*time.Second

// globalPools is the process-wide admission counter.
var globalPools struct {
	mu    sync.Mutex
	count int
}

// globalDialGate bounds concurrent dials across all Sets: an ER diagram walk
// touching hundreds of databases must not issue hundreds of parallel handshakes.
var globalDialGate = make(chan struct{}, 8)

// globalCount reads the admission counter. Callers hold their Set lock, never
// the reverse order (no code takes globalPools.mu and then a Set lock).
func globalCount() int {
	globalPools.mu.Lock()
	defer globalPools.mu.Unlock()
	return globalPools.count
}

// GlobalCount reports the number of open pools (tests and diagnostics).
func GlobalCount() int { return globalCount() }

// SetGlobalLimits adjusts the admission knobs. Products tune them at startup;
// tests lower them to exercise the gate. Not goroutine-safe with concurrent
// Gets — callers are expected to set them before serving.
func SetGlobalLimits(maxPools int, gateTimeout time.Duration) {
	GlobalMaxPools = maxPools
	GlobalGateTimeout = gateTimeout
}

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
	// Global admission gate: evict at most one pool per Get (its close is
	// asynchronous), then wait for the global count to fall. The wait drops the
	// lock and honours ctx/Close so a cancellation releases the caller at once.
	evicted := false
	gateDeadline := time.Now().Add(GlobalGateTimeout)
	waitSeq := s.closeSeq
	for globalCount() >= GlobalMaxPools {
		if !evicted {
			s.evictOldestLocked()
			evicted = true
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			s.mu.Lock()
			return nil, fmt.Errorf("pool: %w", ctx.Err())
		case <-time.After(closeTick):
		}
		s.mu.Lock()
		if globalCount() < GlobalMaxPools {
			break
		}
		if s.closeSeq != waitSeq {
			s.mu.Unlock()
			return nil, fmt.Errorf("pool: closed while waiting for the global admission gate")
		}
		if time.Now().After(gateDeadline) {
			s.mu.Unlock()
			return nil, fmt.Errorf("pool: global pool limit %d reached; evicted pools are still draining", GlobalMaxPools)
		}
	}

	call := &dialCall{done: make(chan struct{})}
	s.dialing[database] = call
	opener := s.open
	dialSeq := s.closeSeq
	s.mu.Unlock()

	// Bound concurrent dials across all Sets; cancellable so a caller does not
	// wait for a slot after it has given up.
	var db *sql.DB
	var err error
	select {
	case globalDialGate <- struct{}{}:
		db, err = opener(database)
		<-globalDialGate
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
		globalPools.mu.Lock()
		globalPools.count++
		globalPools.mu.Unlock()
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
		s.retireLocked(name, db) // decrements the global counter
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
// sink. Callers hold mu. With no Sink, the pool is fenced and closed once its
// in-flight statements drain (bounded by CloseGrace).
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
	// The global counter tracks pools this SDK owns, so it drops once at handoff
	// regardless of who closes the *sql.DB afterwards.
	globalPools.mu.Lock()
	globalPools.count--
	globalPools.mu.Unlock()
	if s.sink != nil {
		s.sink.Retire(database, db)
		return
	}
	// Fence: no new idle connections and no connection survives a single use.
	// After fencing, DB.Close is event-driven rather than polled: database/sql
	// closes each connection as it is released (DB.Close "prevents new queries
	// from starting; waits for all queries that have started processing on the
	// server to finish"), so an in-flight statement finishes normally and its
	// connection closes on release — the release IS the drain event. No 200ms
	// Sleep polling, no background goroutine, no CloseGrace timer is needed
	// for the no-Sink path; the Sink path (products) owns its own grace.
	db.SetConnMaxLifetime(time.Nanosecond)
	db.SetMaxIdleConns(0)
	closeFenced(database, db)
}

// closeFenced closes a fenced pool. Event-driven: database/sql closes each
// connection as it is released, so the in-flight statements finish normally
// and their connections close on release (DB.Close docs). CloseGrace no
// longer caps a Sleep loop here; products needing a stricter bound own it
// through their Sink.
func closeFenced(name string, db *sql.DB) {
	if err := db.Close(); err != nil {
		log.Printf("pool: close evicted pool %q: %v", name, err)
	}
}

// EvictNow reports whether the global admission gate currently has room. It is
// the explicit form callers can use before opening a pool of their own; the
// Get path already applies the same gate internally.
func EvictNow() bool {
	return globalCount() < GlobalMaxPools
}
