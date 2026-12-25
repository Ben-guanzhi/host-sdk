package audit

import (
	"testing"

)

func TestValidator(t *testing.T) {
	v := Validator{}

	// Valid record
	evt := EventRecord{
		Timestamp: "2026-12-25T00:00:00Z",
		Actor:     "user",
		Source:    "query",
		Category:  CategoryExecute,
		Outcome:   OutcomeSuccess,
	}
	if err := v.Validate(evt); err != nil {
		t.Errorf("valid record: %v", err)
	}

	// Missing timestamp
	evt2 := EventRecord{Actor: "user", Source: "query", Category: CategoryExecute, Outcome: OutcomeSuccess}
	if err := v.Validate(evt2); err == nil {
		t.Error("expected error for missing timestamp")
	}

	// Missing actor
	evt3 := EventRecord{Timestamp: "2026-12-25T00:00:00Z", Source: "query", Category: CategoryExecute, Outcome: OutcomeSuccess}
	if err := v.Validate(evt3); err == nil {
		t.Error("expected error for missing actor")
	}

	// Missing source
	evt4 := EventRecord{Timestamp: "2026-12-25T00:00:00Z", Actor: "user", Category: CategoryExecute, Outcome: OutcomeSuccess}
	if err := v.Validate(evt4); err == nil {
		t.Error("expected error for missing source")
	}

	// Missing category
	evt5 := EventRecord{Timestamp: "2026-12-25T00:00:00Z", Actor: "user", Source: "query", Outcome: OutcomeSuccess}
	if err := v.Validate(evt5); err == nil {
		t.Error("expected error for missing category")
	}

	// Missing outcome
	evt6 := EventRecord{Timestamp: "2026-12-25T00:00:00Z", Actor: "user", Source: "query", Category: CategoryExecute}
	if err := v.Validate(evt6); err == nil {
		t.Error("expected error for missing outcome")
	}
}

func TestMemorySink(t *testing.T) {
	sink := NewMemorySink()
	evt := EventRecord{
		Timestamp: "2026-12-25T00:00:00Z",
		Actor:     "user",
		Source:    "query",
		Category:  CategoryExecute,
		Outcome:   OutcomeSuccess,
		Details:   map[string]any{"rows": 5},
	}
	if err := sink.Emit(evt); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	if got := sink.Len(); got != 1 {
		t.Errorf("Len = %d, want 1", got)
	}
	events := sink.Events()
	if len(events) != 1 {
		t.Errorf("Events() = %d events, want 1", len(events))
	}
	if events[0].CorrelationID != "" {
		t.Errorf("CorrelationID = %q, want empty", events[0].CorrelationID)
	}
}

func TestSinkWithMaxEvents(t *testing.T) {
	inner := NewMemorySink()
	sink := NewSink(inner, 2)

	for range 2 {
		evt := EventRecord{
			Timestamp: "2026-12-25T00:00:00Z",
			Actor:     "user",
			Source:    "query",
			Category:  CategoryExecute,
			Outcome:   OutcomeSuccess,
		}
		if err := sink.Emit(evt); err != nil {
			t.Fatalf("Emit: %v", err)
		}
	}
	// Third event should fail due to cap
	evt := EventRecord{
		Timestamp: "2026-12-25T00:00:00Z",
		Actor:     "user",
		Source:    "query",
		Category:  CategoryExecute,
		Outcome:   OutcomeSuccess,
	}
	if err := sink.Emit(evt); err == nil {
		t.Error("expected error when sink is full")
	}
}

func TestSinkValidation(t *testing.T) {
	inner := NewMemorySink()
	sink := NewSink(inner, 10)

	evt := EventRecord{Source: "query", Category: CategoryExecute, Outcome: OutcomeSuccess} // missing actor
	if err := sink.Emit(evt); err == nil {
		t.Error("expected error for invalid event")
	}
	// Timestamp is auto-filled before validation, so the record is stored with one.
	evt.Actor = "user"
	if err := sink.Emit(evt); err != nil {
		t.Fatalf("Emit with auto-filled timestamp: %v", err)
	}
	if got := inner.Events()[0].Timestamp; got == "" {
		t.Error("expected auto-filled timestamp")
	}
}


