package hooks

import (
	"context"
	"testing"
)

func TestRegisterAndHooksFor(t *testing.T) {
	r := NewRunner()
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyIgnore, Fn: func(ctx context.Context, connID string) error { return nil }})
	r.Register(Hook{Phase: PhasePostConnect, Policy: PolicyWarn, Fn: func(ctx context.Context, connID string) error { return nil }})

	if got := len(r.HooksFor(PhasePreConnect)); got != 1 {
		t.Errorf("HooksFor(pre_connect) = %d, want 1", got)
	}
	if got := len(r.HooksFor(PhasePostConnect)); got != 1 {
		t.Errorf("HooksFor(post_connect) = %d, want 1", got)
	}
	if got := len(r.HooksFor(PhasePreDisconnect)); got != 0 {
		t.Errorf("HooksFor(pre_disconnect) = %d, want 0", got)
	}
}

func TestRunSuccess(t *testing.T) {
	r := NewRunner()
	r.Register(Hook{Phase: PhasePostConnect, Policy: PolicyWarn, Fn: func(ctx context.Context, connID string) error { return nil }})

	results, err := r.Run(context.Background(), PhasePostConnect, "conn-1")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("results = %d, want 1", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("result.Err = %v, want nil", results[0].Err)
	}
}

func TestRunDisconnectPolicy(t *testing.T) {
	r := NewRunner()
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyDisconnect, Fn: func(ctx context.Context, connID string) error { return context.DeadlineExceeded }})
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyIgnore, Fn: func(ctx context.Context, connID string) error { return nil }})

	results, err := r.Run(context.Background(), PhasePreConnect, "conn-1")
	if err == nil {
		t.Fatal("expected error for disconnect policy")
	}
	if len(results) != 1 {
		t.Errorf("results = %d, want 1 (stopped after first)", len(results))
	}
}

func TestRunWarnPolicy(t *testing.T) {
	r := NewRunner()
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyWarn, Fn: func(ctx context.Context, connID string) error { return context.DeadlineExceeded }})
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyIgnore, Fn: func(ctx context.Context, connID string) error { return nil }})

	results, err := r.Run(context.Background(), PhasePreConnect, "conn-1")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(results) != 2 {
		t.Errorf("results = %d, want 2 (continued after warn)", len(results))
	}
}

func TestHasHooks(t *testing.T) {
	r := NewRunner()
	if r.HasHooks(PhasePreConnect) {
		t.Error("expected false before registration")
	}
	r.Register(Hook{Phase: PhasePreConnect, Policy: PolicyIgnore})
	if !r.HasHooks(PhasePreConnect) {
		t.Error("expected true after registration")
	}
}
