package extension

import (
	"context"
	"errors"
	"testing"
)

type denyAI struct{}

func (denyAI) Policies() []string { return []string{"ai"} }
func (denyAI) Check(context.Context, Policy) (Decision, error) {
	return Decision{Allowed: false, Reason: "licence required"}, nil
}

type fakeSink struct{ lines []string }

func (s *fakeSink) WriteLog(r LogRecord) { s.lines = append(s.lines, r.Level+" "+r.Message) }

// policy-enforcer and log-sink were added to the contract for the db-dev merge
// (P3). They are attached and looked up like every other extension point, and
// an object that does not implement the interface is still refused.
func TestPolicyEnforcerAndLogSinkPoints(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	points := NewPoints()
	points.Bind(m)
	enforcer, sink := &denyAI{}, &fakeSink{}
	for _, c := range []struct {
		id   string
		impl any
	}{
		{"ext.policy", enforcer}, {"ext.log", sink},
	} {
		if _, err := m.Install(ctx, InstallOptions{ID: c.id, Version: "1.0.0", Runtime: "inproc"}); err != nil {
			t.Fatal(err)
		}
		if err := m.Enable(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := points.Attach("ext.policy", KindPolicyEnforcer, enforcer); err != nil {
		t.Fatal(err)
	}
	if err := points.Attach("ext.log", KindLogSink, sink); err != nil {
		t.Fatal(err)
	}
	if got := points.PolicyEnforcers(); len(got) != 1 {
		t.Fatalf("PolicyEnforcers = %d, want 1", len(got))
	}
	if got := points.LogSinks(); len(got) != 1 {
		t.Fatalf("LogSinks = %d, want 1", len(got))
	}
	d, err := points.PolicyEnforcers()[0].Check(ctx, Policy{Capability: "ai"})
	if err != nil || d.Allowed {
		t.Fatalf("Check = %+v, %v; want denied, nil error", d, err)
	}
	points.LogSinks()[0].WriteLog(LogRecord{Level: "INFO", Message: "x"})
	if len(sink.lines) != 1 {
		t.Fatalf("sink got %d lines", len(sink.lines))
	}
	if err := points.Attach("ext.log", KindLogSink, enforcer); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("attaching a policy enforcer as log sink: %v, want ErrWrongKind", err)
	}
}
