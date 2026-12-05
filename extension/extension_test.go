package extension

import (
	"errors"
	"sync"
	"testing"
)

// Every (state, event) pair not in the table of state.go must be rejected and
// leave the state unchanged.
func TestNextRejectsIllegalTransitions(t *testing.T) {
	illegal := []struct {
		from State
		ev   Event
	}{
		{Absent, Enable}, {Absent, Disable}, {Absent, Uninstall}, {Absent, Rollback},
		{Installed, Disable}, {Installed, Install},
		{Enabled, Enable}, {Enabled, Install},
		{Disabled, Disable}, {Disabled, Rollback}, {Disabled, Install},
	}
	for _, c := range illegal {
		next, err := Next(c.from, c.ev)
		if !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("Next(%s, %d) = %s, %v; want ErrInvalidTransition", c.from, c.ev, next, err)
		}
		if next != c.from {
			t.Errorf("Next(%s, %d) changed the state to %s", c.from, c.ev, next)
		}
		if CanTransition(c.from, c.ev) {
			t.Errorf("CanTransition(%s, %d) = true; want false", c.from, c.ev)
		}
	}
	legal := []struct {
		from State
		ev   Event
		want State
	}{
		{Absent, Install, Installed},
		{Installed, Enable, Enabled}, {Installed, Uninstall, Absent}, {Installed, Rollback, Absent},
		{Enabled, Disable, Disabled}, {Enabled, Uninstall, Absent}, {Enabled, Rollback, Installed},
		{Disabled, Enable, Enabled}, {Disabled, Uninstall, Absent},
	}
	for _, c := range legal {
		got, err := Next(c.from, c.ev)
		if err != nil || got != c.want {
			t.Errorf("Next(%s, %d) = %s, %v; want %s", c.from, c.ev, got, err, c.want)
		}
	}
}

func TestBrokerDeniesUndeclaredPermission(t *testing.T) {
	var audit []AuditEntry
	b := NewBroker(BrokerOptions{Audit: func(e AuditEntry) { audit = append(audit, e) }})
	b.Declare("ext.a", []string{"net:db", "fs:read-config"})

	if err := b.Require("ext.a", "net:db"); err != nil {
		t.Fatalf("declared permission denied: %v", err)
	}
	if err := b.Require("ext.a", "fs:write-data"); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("undeclared permission: got %v, want ErrNotPermitted", err)
	}
	if err := b.Require("ext.unknown", "net:db"); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("component without declaration: got %v, want ErrNotPermitted", err)
	}
	if len(audit) != 2 {
		t.Fatalf("audit entries = %d, want 2 (one per denial)", len(audit))
	}
	if audit[0] != (AuditEntry{Component: "ext.a", Permission: "fs:write-data", At: audit[0].At}) {
		t.Errorf("audit entry carries more than the capability name: %+v", audit[0])
	}
}

func TestBrokerPolicyWithholdsDeclaredPermission(t *testing.T) {
	b := NewBroker(BrokerOptions{Policy: func(_, p string) bool { return p != "ui:clipboard" }})
	b.Declare("ext.a", []string{"ui:clipboard", "net:mcp"})
	if err := b.Require("ext.a", "ui:clipboard"); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("withheld permission: got %v, want ErrNotPermitted", err)
	}
	if err := b.Require("ext.a", "net:mcp"); err != nil {
		t.Fatalf("allowed permission denied: %v", err)
	}
}

func TestBrokerRevokeDeniesEverything(t *testing.T) {
	b := NewBroker(BrokerOptions{})
	b.Declare("ext.a", []string{"net:db"})
	b.Revoke("ext.a")
	if err := b.Require("ext.a", "net:db"); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("after revoke: got %v, want ErrNotPermitted", err)
	}
	if got := b.Declared("ext.a"); len(got) != 0 {
		t.Fatalf("Declared after revoke = %v, want empty", got)
	}
}

func TestBrokerConcurrentRequire(t *testing.T) {
	var mu sync.Mutex
	count := 0
	b := NewBroker(BrokerOptions{Audit: func(AuditEntry) { mu.Lock(); count++; mu.Unlock() }})
	b.Declare("ext.a", []string{"net:db"})
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = b.Require("ext.a", "net:db")
			_ = b.Require("ext.a", "process:spawn")
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if count != 64 {
		t.Fatalf("audit entries = %d, want 64", count)
	}
}
