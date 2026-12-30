package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
	"github.com/Ben-guanzhi/host-sdk/driverregistry"
)

func registerFakeFactory(t *testing.T, kind dscore.DatabaseKind) {
	t.Helper()
	dscore.RegisterFactory(kind, func(_ context.Context, spec dscore.ConnSpec, _ dscore.PoolConfig) (dscore.Driver, error) {
		return &fakeDriver{kind: spec.Kind}, nil
	})
	t.Cleanup(func() { _ = dscore.UnregisterFactory(kind) })
}

// ---- happy path: linked library selected ----

func TestSelectEmbeddedWhenLibraryAvailable(t *testing.T) {
	lib := newFakeLibrary()
	r := New(DefaultPolicy(lib))
	route, err := r.Select(context.Background(), dscore.KindSQLite)
	if err != nil {
		t.Fatal(err)
	}
	if !route.Embedded || route.Fallback || route.Source != "embedded" {
		t.Fatalf("route = %+v, want embedded", route)
	}
	if lib.handles != 1 {
		t.Fatalf("handshake calls = %d, want 1", lib.handles)
	}
	// Cached: a second Select must not re-handshake.
	if _, err := r.Select(context.Background(), dscore.KindSQLite); err != nil {
		t.Fatal(err)
	}
	if lib.handles != 1 {
		t.Fatalf("handshake cached incorrectly: %d calls", lib.handles)
	}
}

// ---- negotiation switch is the rollback lever ----

func TestNegotiationDisabledFallsBackToV4(t *testing.T) {
	const kind dscore.DatabaseKind = "embed-disabled-engine"
	registerFakeFactory(t, kind)
	lib := newFakeLibrary()
	p := DefaultPolicy(lib)
	p.Negotiation.Enabled = false
	r := New(p)

	route, err := r.Select(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	if route.Embedded || !route.Fallback || route.Source != driverregistry.SourceInTree {
		t.Fatalf("route = %+v, want in-tree fallback", route)
	}
	if lib.handles != 0 {
		t.Fatalf("handshake must not be attempted when disabled; got %d", lib.handles)
	}
	if route.Reason.Code != ErrNegotiationDisabled {
		t.Fatalf("reason = %+v, want negotiation disabled", route.Reason)
	}
}

// ---- no library injected: honest fallback, never "connected" ----

func TestNoLibraryFallsBackHonestly(t *testing.T) {
	const kind dscore.DatabaseKind = "embed-absent-engine"
	registerFakeFactory(t, kind)
	r := New(DefaultPolicy(nil))

	route, err := r.Select(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	if route.Embedded || route.Source != driverregistry.SourceInTree || !route.Fallback {
		t.Fatalf("route = %+v, want in-tree fallback", route)
	}
	if route.Reason.Code != ErrNoEmbeddedLibrary || !strings.Contains(route.Reason.Message, "no embedded library") {
		t.Fatalf("reason must say unavailable, got %+v", route.Reason)
	}
	// Call must not pretend to be linked.
	if _, err := r.Call(context.Background(), CapSQLRisk, []byte(`{"sql":"select 1"}`)); !errors.Is(err, ErrEmbeddedUnavailable) {
		t.Fatalf("call without library: want unavailable, got %v", err)
	}
}

// ---- ABI mismatch is a hard gate, NOT a silent fallback ----

func TestABIMismatchIsRejectedNotDowngraded(t *testing.T) {
	lib := newFakeLibrary()
	d := goodDescriptor()
	d.Header.MinABIVersion = 2
	d.Header.ABIVersion = 2 // host v1 outside [2,2]
	lib.desc = d
	r := New(DefaultPolicy(lib))

	_, err := r.Select(context.Background(), dscore.KindSQLite)
	if !errors.Is(err, ErrABIMismatchSentinel) {
		t.Fatalf("want ABI mismatch rejection, got %v", err)
	}
	_, _, err = r.Open(context.Background(), dscore.ConnSpec{Kind: dscore.KindSQLite}, dscore.PoolConfig{})
	if !errors.Is(err, ErrABIMismatchSentinel) {
		t.Fatalf("Open must also reject mismatch, got %v", err)
	}
}

func TestHandshakeInternalErrorIsRejected(t *testing.T) {
	lib := newFakeLibrary()
	lib.handErr = errors.New("cgo load failed")
	r := New(DefaultPolicy(lib))
	if _, err := r.Select(context.Background(), dscore.KindSQLite); err == nil ||
		!strings.Contains(err.Error(), "cgo load failed") {
		t.Fatalf("want handshake error surfaced, got %v", err)
	}
}

func TestTypedLibraryErrorPreservesCode(t *testing.T) {
	lib := newFakeLibrary()
	lib.handErr = &ABIErrorValue{Code: ErrCapabilityNotPure, Message: "driver export attempted"}
	r := New(DefaultPolicy(lib))
	if _, err := r.Select(context.Background(), dscore.KindSQLite); !errors.Is(err, ErrCapabilityNotPureSentinel) {
		t.Fatalf("want typed capability-not-pure, got %v", err)
	}
}

// ---- v4 fallback still respects in-tree-first and sidecar registration ----

func TestFallbackPrefersSidecarForNewKind(t *testing.T) {
	const kind dscore.DatabaseKind = "embed-fallback-sidecar"
	lib := newFakeLibrary()
	p := DefaultPolicy(lib)
	p.Negotiation.Enabled = false // exercise the switch-off path
	r := New(p)
	called := false
	if err := r.RegisterSidecar(kind, func(context.Context, dscore.ConnSpec, dscore.PoolConfig) (dscore.Driver, error) {
		called = true
		return &fakeDriver{kind: kind}, nil
	}); err != nil {
		t.Fatal(err)
	}
	route, err := r.Select(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	if route.Source != driverregistry.SourceSidecar || !route.Fallback {
		t.Fatalf("route = %+v, want sidecar fallback", route)
	}
	drv, route2, err := r.Open(context.Background(), dscore.ConnSpec{Kind: kind}, dscore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	if !called || route2.Source != driverregistry.SourceSidecar {
		t.Fatalf("sidecar called=%v route=%+v", called, route2)
	}
}

func TestFallbackInTreeWinsOverRegisteredSidecar(t *testing.T) {
	const kind dscore.DatabaseKind = "embed-fallback-intree"
	registerFakeFactory(t, kind)
	r := New(DefaultPolicy(nil))
	called := false
	if err := r.RegisterSidecar(kind, func(context.Context, dscore.ConnSpec, dscore.PoolConfig) (dscore.Driver, error) {
		called = true
		return &fakeDriver{kind: kind}, nil
	}); err == nil {
		t.Fatal("sidecar registration for an in-tree kind must be rejected (manifest shadowing)")
	}
	route, err := r.Select(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	if route.Source != driverregistry.SourceInTree || called {
		t.Fatalf("route=%+v sidecarCalled=%v, want in-tree", route, called)
	}
}

func TestOpenPropagatesInProcessDriverSurface(t *testing.T) {
	const kind dscore.DatabaseKind = "embed-open-surface"
	registerFakeFactory(t, kind)
	r := New(DefaultPolicy(newFakeLibrary()))
	drv, route, err := r.Open(context.Background(), dscore.ConnSpec{Kind: kind}, dscore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	// Even on the embedded route, Open resolves a normal dbcore.Driver: session
	// and execute semantics never change; only pure calls skip IPC.
	if drv.Kind() != kind || !route.Embedded {
		t.Fatalf("drv.Kind=%s route=%+v", drv.Kind(), route)
	}
}

// ---- field-by-field parity with in-process calls ----

func TestCapabilityParityWithInProcess(t *testing.T) {
	lib := newFakeLibrary()
	r := New(DefaultPolicy(lib))
	ctx := context.Background()

	// sqlformat: both sides marshal sqlformat.Format's result.
	formatReq, _ := json.Marshal(sqlRequest{SQL: "select a,b from t where a=1"})
	gotFormat, err := r.Call(ctx, CapSQLFormat, formatReq)
	if err != nil {
		t.Fatal(err)
	}
	wantFormat, _ := json.Marshal(sqlFormatResponse{SQL: sqlformat.Format("select a,b from t where a=1")})
	if string(gotFormat) != string(wantFormat) {
		t.Fatalf("sqlformat: got %s want %s", gotFormat, wantFormat)
	}

	// sqlrisk: compare the full JSON object field by field.
	riskReq, _ := json.Marshal(sqlRequest{SQL: "DELETE FROM users"})
	gotRisk, err := r.Call(ctx, CapSQLRisk, riskReq)
	if err != nil {
		t.Fatal(err)
	}
	wantRisk, _ := json.Marshal(sqlrisk.Assess("DELETE FROM users"))
	if !jsonEqual(gotRisk, wantRisk) {
		t.Fatalf("sqlrisk: got %s want %s", gotRisk, wantRisk)
	}

	// masking: compare masked rows element by element after JSON round-trip.
	cols := []string{"id", "email"}
	rows := [][]any{{1, "alice@example.com"}, {2, "bob@example.com"}}
	maskReq, _ := json.Marshal(maskRequest{Columns: cols, Rows: rows})
	gotMask, err := r.Call(ctx, CapMasking, maskReq)
	if err != nil {
		t.Fatal(err)
	}
	pol := masking.Default()
	wantRows := make([][]any, 0, len(rows))
	for _, row := range rows {
		wantRows = append(wantRows, pol.RowInterface(cols, row))
	}
	wantMask, _ := json.Marshal(maskResponse{Rows: wantRows})
	if !jsonEqual(gotMask, wantMask) {
		t.Fatalf("masking: got %s want %s", gotMask, wantMask)
	}

	// schemadiff: compare the entry slice structurally.
	src := schemadiff.Snapshot{Tables: []schemadiff.Table{{Name: "users"}}}
	tgt := schemadiff.Snapshot{Tables: []schemadiff.Table{}}
	diffReq, _ := json.Marshal(schemaDiffRequest{Source: mustJSON(t, src), Target: mustJSON(t, tgt)})
	gotDiff, err := r.Call(ctx, CapSchemaDiff, diffReq)
	if err != nil {
		t.Fatal(err)
	}
	wantDiff, _ := json.Marshal(schemadiff.Diff(&src, &tgt, schemadiff.Options{}))
	if !jsonEqual(gotDiff, wantDiff) {
		t.Fatalf("schemadiff: got %s want %s", gotDiff, wantDiff)
	}
}

func TestCallRejectsImpureCapability(t *testing.T) {
	r := New(DefaultPolicy(newFakeLibrary()))
	if _, err := r.Call(context.Background(), "driver.connect", nil); !errors.Is(err, ErrCapabilityNotPureSentinel) {
		t.Fatalf("want capability-not-pure, got %v", err)
	}
}

func TestCallJSON(t *testing.T) {
	r := New(DefaultPolicy(newFakeLibrary()))
	var out sqlFormatResponse
	if err := r.CallJSON(context.Background(), CapSQLFormat,
		sqlRequest{SQL: "update t set a=1"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.SQL != sqlformat.Format("update t set a=1") {
		t.Fatalf("CallJSON: got %q", out.SQL)
	}
}

// ---- concurrent handshake must happen exactly once ----

func TestConcurrentNegotiateHandshakesOnce(t *testing.T) {
	lib := newFakeLibrary()
	r := New(DefaultPolicy(lib))
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.Select(context.Background(), dscore.KindSQLite)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if lib.handles != 1 {
		t.Fatalf("handshake calls = %d, want 1", lib.handles)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &y); err != nil {
		return false
	}
	xj, _ := json.Marshal(x)
	yj, _ := json.Marshal(y)
	return string(xj) == string(yj)
}
