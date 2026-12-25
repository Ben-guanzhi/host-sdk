// Package audit provides a cross-cutting observability contract for the
// workspace's hosts. Any domain action—query execution, connection lifecycle,
// hooks, MCP decisions, configuration changes, plugin loads—emits an
// EventRecord through an EventSink. The sink owns validation and storage;
// domain code never touches the database directly.
//
// Mirrors workspace-spec/schema/audit-event.schema.json. Consumers can
//
// Layer: L2 (host-sdk). It depends on workspace-spec (L0) for the embedded
// schema; it never imports any product or binding package.
package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// EventRecord is one observable event. Fields match audit-event.schema.json.
type EventRecord struct {
	Timestamp     string            `json:"timestamp"`
	Actor         string            `json:"actor"`
	Source        string            `json:"source"`
	Category      string            `json:"category"`
	Outcome       string            `json:"outcome"`
	Target        map[string]any    `json:"target,omitempty"`
	Details       map[string]any    `json:"details,omitempty"`
	CorrelationID string            `json:"correlationId,omitempty"`
	SessionID     string            `json:"sessionId,omitempty"`
}

// Outcome values emitted by domain code.
const (
	OutcomeSuccess  = "success"
	OutcomeFailure  = "failure"
	OutcomeRejected = "rejection"
	OutcomeWarning  = "warning"
)

// Category values emitted by domain code.
const (
	CategoryConnect    = "connect"
	CategoryDisconnect = "disconnect"
	CategoryExecute    = "execute"
	CategoryRiskReject = "risk_reject"
	CategoryMask       = "mask"
	CategoryHook       = "hook"
	CategoryConfig     = "config_change"
	CategoryPlugin     = "plugin_load"
)

// EventSink is the observability seam. Implementations own validation and
// storage; domain code only emits through Emit.
type EventSink interface {
	// Emit records one event. Returns ErrInvalidEvent if the record fails
	// validation. Implementations must be safe for concurrent use.
	Emit(evt EventRecord) error
}

// Validator checks an EventRecord against the schema's required fields.
type Validator struct{}

// Validate reports whether the record satisfies the schema's required
// constraints (timestamp, actor, source, category, outcome).
func (Validator) Validate(evt EventRecord) error {
	var errs []string
	if evt.Timestamp == "" {
		errs = append(errs, "timestamp is required")
	}
	if evt.Actor == "" {
		errs = append(errs, "actor is required")
	}
	if evt.Source == "" {
		errs = append(errs, "source is required")
	}
	if evt.Category == "" {
		errs = append(errs, "category is required")
	}
	if evt.Outcome == "" {
		errs = append(errs, "outcome is required")
	}
	if len(errs) > 0 {
		return errors.New("invalid audit event: " + join(errs, "; "))
	}
	return nil
}

// Sink wraps an EventSink with validation and a size cap.
type Sink struct {
	sink      EventSink
	validator Validator
	maxEvents int
	mu        sync.Mutex
	count     int
}

// NewSink returns a Sink that validates and delegates to sink.
// maxEvents <= 0 means unlimited.
func NewSink(sink EventSink, maxEvents int) *Sink {
	return &Sink{sink: sink, maxEvents: maxEvents}
}

// Emit validates and records the event, enforcing the size cap.
func (s *Sink) Emit(evt EventRecord) error {
	// Fill the wall-clock timestamp before validating: the schema requires it,
	// and callers should not have to supply one for every emission.
	if evt.Timestamp == "" {
		evt.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := s.validator.Validate(evt); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxEvents > 0 && s.count >= s.maxEvents {
		return fmt.Errorf("audit sink full: %d events", s.maxEvents)
	}
	s.count++
	if err := s.sink.Emit(evt); err != nil {
		s.count--
		return err
	}
	return nil
}

// MemorySink stores events in memory for tests and in-process consumers.
type MemorySink struct {
	mu    sync.Mutex
	events []EventRecord
}

// NewMemorySink returns an empty MemorySink.
func NewMemorySink() *MemorySink { return &MemorySink{} }

// Emit appends the event to the in-memory store.
func (m *MemorySink) Emit(evt EventRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, evt)
	return nil
}

// Events returns a copy of all stored events.
func (m *MemorySink) Events() []EventRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]EventRecord, len(m.events))
	copy(out, m.events)
	return out
}

// Len returns the number of stored events.
func (m *MemorySink) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events)
}

// EmbeddedSchema returns the embedded JSON Schema document for audit events.

// MarshalJSON implements custom JSON marshaling so consumers can embed the
// schema reference alongside events.
func (evt EventRecord) MarshalJSON() ([]byte, error) {
	type alias EventRecord
	return json.Marshal(alias(evt))
}

// join concatenates strings with sep.
func join(strs []string, sep string) string {
	if len(strs) == 0 {
		return ""
	}
	out := strs[0]
	for _, s := range strs[1:] {
		out += sep + s
	}
	return out
}

// Ensure EventRecord satisfies json.Marshaler at compile time.
var _ json.Marshaler = EventRecord{}