package session

import (
	"context"
	"errors"
	"testing"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/hooks"
)

type fakeManager struct {
	openCalls  int
	closeCalls int
	lastSpec   ConnectionSpec
}

func (f *fakeManager) Open(_ context.Context, spec ConnectionSpec, _, _ string) (Handle, error) {
	f.openCalls++
	f.lastSpec = spec
	return Handle{ID: "s-1", ConnectionID: spec.ID}, nil
}

func (f *fakeManager) Close(_ context.Context, _ string) error {
	f.closeCalls++
	return nil
}

func (f *fakeManager) Connection(_ context.Context, _ string) (dscore.Connection, error) {
	return dscore.Connection{}, dscore.ErrNotSupported
}

func TestHookedManagerRunsConnectPhases(t *testing.T) {
	var phases []hooks.Phase
	r := hooks.NewRunner()
	r.Register(hooks.Hook{Phase: hooks.PhasePreConnect, Policy: hooks.PolicyIgnore, Fn: func(context.Context, string) error {
		phases = append(phases, hooks.PhasePreConnect)
		return nil
	}})
	r.Register(hooks.Hook{Phase: hooks.PhasePostConnect, Policy: hooks.PolicyIgnore, Fn: func(context.Context, string) error {
		phases = append(phases, hooks.PhasePostConnect)
		return nil
	}})

	inner := &fakeManager{}
	m := NewHookedManager(inner, r)

	h, err := m.Open(context.Background(), ConnectionSpec{ID: "c-1", Kind: KindSQLite}, "db", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if h.ID != "s-1" {
		t.Fatalf("handle id = %q", h.ID)
	}
	if len(phases) != 2 || phases[0] != hooks.PhasePreConnect || phases[1] != hooks.PhasePostConnect {
		t.Fatalf("phases = %v, want [pre_connect post_connect]", phases)
	}
	if inner.openCalls != 1 {
		t.Fatalf("inner.openCalls = %d, want 1", inner.openCalls)
	}
}

func TestHookedManagerPreConnectDisconnectAborts(t *testing.T) {
	r := hooks.NewRunner()
	r.Register(hooks.Hook{Phase: hooks.PhasePreConnect, Policy: hooks.PolicyDisconnect, Fn: func(context.Context, string) error {
		return errors.New("denied by policy")
	}})

	inner := &fakeManager{}
	m := NewHookedManager(inner, r)

	_, err := m.Open(context.Background(), ConnectionSpec{ID: "c-1"}, "", "")
	if err == nil {
		t.Fatal("expected PreConnect disconnect policy to abort Open")
	}
	if inner.openCalls != 0 {
		t.Fatalf("inner.Open called %d times, want 0", inner.openCalls)
	}
}

func TestHookedManagerPostConnectDisconnectRollsBack(t *testing.T) {
	r := hooks.NewRunner()
	r.Register(hooks.Hook{Phase: hooks.PhasePostConnect, Policy: hooks.PolicyDisconnect, Fn: func(context.Context, string) error {
		return errors.New("post-connect check failed")
	}})

	inner := &fakeManager{}
	m := NewHookedManager(inner, r)

	_, err := m.Open(context.Background(), ConnectionSpec{ID: "c-1"}, "", "")
	if err == nil {
		t.Fatal("expected PostConnect disconnect policy to fail Open")
	}
	if inner.openCalls != 1 || inner.closeCalls != 1 {
		t.Fatalf("open=%d close=%d, want 1/1 (opened session must be closed)", inner.openCalls, inner.closeCalls)
	}
}

func TestHookedManagerCloseRunsPhases(t *testing.T) {
	var phases []hooks.Phase
	r := hooks.NewRunner()
	r.Register(hooks.Hook{Phase: hooks.PhasePreDisconnect, Policy: hooks.PolicyIgnore, Fn: func(context.Context, string) error {
		phases = append(phases, hooks.PhasePreDisconnect)
		return nil
	}})
	r.Register(hooks.Hook{Phase: hooks.PhasePostDisconnect, Policy: hooks.PolicyIgnore, Fn: func(context.Context, string) error {
		phases = append(phases, hooks.PhasePostDisconnect)
		return nil
	}})

	inner := &fakeManager{}
	m := NewHookedManager(inner, r)

	if err := m.Close(context.Background(), "s-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(phases) != 2 || phases[0] != hooks.PhasePreDisconnect || phases[1] != hooks.PhasePostDisconnect {
		t.Fatalf("phases = %v", phases)
	}
	if inner.closeCalls != 1 {
		t.Fatalf("inner.closeCalls = %d, want 1", inner.closeCalls)
	}
}

func TestHookedManagerPreDisconnectAbortsClose(t *testing.T) {
	r := hooks.NewRunner()
	r.Register(hooks.Hook{Phase: hooks.PhasePreDisconnect, Policy: hooks.PolicyDisconnect, Fn: func(context.Context, string) error {
		return errors.New("cannot disconnect")
	}})

	inner := &fakeManager{}
	m := NewHookedManager(inner, r)

	if err := m.Close(context.Background(), "s-1"); err == nil {
		t.Fatal("expected PreDisconnect disconnect policy to abort Close")
	}
	if inner.closeCalls != 0 {
		t.Fatalf("inner.Close called %d times, want 0", inner.closeCalls)
	}
}
