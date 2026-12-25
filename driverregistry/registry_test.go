package driverregistry

import (
	"context"
	"errors"
	"testing"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/session"
)

type fakeDriver struct{ kind dscore.DatabaseKind }

func (f *fakeDriver) Kind() dscore.DatabaseKind       { return f.kind }
func (f *fakeDriver) Ping(context.Context) error      { return nil }
func (f *fakeDriver) Close() error                    { return nil }
func (f *fakeDriver) AsSQL() (dscore.SQLDriver, bool) { return nil, false }
func (f *fakeDriver) AsKV() (dscore.KVDriver, bool)   { return nil, false }

func TestResolvePrefersInTree(t *testing.T) {
	const kind dscore.DatabaseKind = "in-tree-test-engine"
	// Register a factory for a unique kind; this proves the default in-tree
	// path without importing an engine package (which would pull in deps not
	// in host-sdk's go.sum).
	dscore.RegisterFactory(kind, func(_ context.Context, spec dscore.ConnSpec, _ dscore.PoolConfig) (dscore.Driver, error) {
		return &fakeDriver{kind: spec.Kind}, nil
	})
	t.Cleanup(func() { _ = dscore.UnregisterFactory(kind) })

	r := New()

	// Sidecar registration for an in-tree kind must be rejected (manifest
	// shadowing protection).
	called := false
	err := r.RegisterSidecar(session.Kind(kind), func(context.Context, dscore.ConnSpec, dscore.PoolConfig) (dscore.Driver, error) {
		called = true
		return &fakeDriver{kind: kind}, nil
	})
	if err == nil {
		t.Fatal("expected sidecar registration for in-tree kind to be rejected")
	}

	// Resolve must use the in-tree factory.
	drv, src, err := r.Resolve(context.Background(), dscore.ConnSpec{Kind: kind}, dscore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	if src != SourceInTree || called {
		t.Fatalf("source=%s sidecarCalled=%v; want in-tree,false", src, called)
	}
}

func TestResolveSidecarForNewKind(t *testing.T) {
	r := New()
	const newKind dscore.DatabaseKind = "community-engine"
	called := false
	if err := r.RegisterSidecar(session.Kind(newKind), func(_ context.Context, spec dscore.ConnSpec, _ dscore.PoolConfig) (dscore.Driver, error) {
		called = true
		return &fakeDriver{kind: newKind}, nil
	}); err != nil {
		t.Fatal(err)
	}
	drv, src, err := r.Resolve(context.Background(), dscore.ConnSpec{Kind: newKind}, dscore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	if src != SourceSidecar || !called {
		t.Fatalf("source=%s sidecarCalled=%v; want sidecar,true", src, called)
	}
	if got := r.RegisteredSidecars(); len(got) != 1 || got[0] != session.Kind(newKind) {
		t.Fatalf("RegisteredSidecars = %v", got)
	}
}

func TestResolveUnsupported(t *testing.T) {
	r := New()
	_, _, err := r.Resolve(context.Background(), dscore.ConnSpec{Kind: "absent"}, dscore.PoolConfig{})
	if !errors.Is(err, dscore.ErrNotSupported) {
		t.Fatalf("want ERR_NOT_SUPPORTED, got %v", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	r := New()
	const k session.Kind = "dup-engine"
	if err := r.RegisterSidecar(k, nil); err == nil {
		t.Fatal("nil opener must be rejected")
	}
	opener := func(context.Context, dscore.ConnSpec, dscore.PoolConfig) (dscore.Driver, error) {
		return &fakeDriver{kind: dscore.DatabaseKind(k)}, nil
	}
	if err := r.RegisterSidecar(k, opener); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterSidecar(k, opener); err == nil {
		t.Fatal("duplicate registration must be rejected")
	}
}
