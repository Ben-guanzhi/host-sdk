package extension

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func opts(id string) InstallOptions {
	return InstallOptions{ID: id, Version: "1.0.0", Runtime: "inproc", Permissions: []string{"net:db"}}
}

func soft(id string) Dependency { return Dependency{ID: id, Version: ">=1.0.0", Optional: true} }

func mustState(t *testing.T, m *Manager, id string, want State) {
	t.Helper()
	s, ok := m.Get(id)
	if !ok {
		if want == Absent {
			return
		}
		t.Fatalf("%s: not registered, want %s", id, want)
	}
	if s.State != want {
		t.Fatalf("%s: state = %s, want %s", id, s.State, want)
	}
}

func TestLifecycleHappyPath(t *testing.T) {
	ctx := context.Background()
	var order []string
	mu := sync.Mutex{}
	hooks := Hooks{
		Enable: func(_ context.Context, id string) error {
			mu.Lock()
			order = append(order, "enable:"+id)
			mu.Unlock()
			return nil
		},
		Disable: func(_ context.Context, id string) error {
			mu.Lock()
			order = append(order, "disable:"+id)
			mu.Unlock()
			return nil
		},
	}
	m := NewManager(&MemoryStore{}, nil, hooks)

	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatalf("install: %v", err)
	}
	mustState(t, m, "ext.a", Installed)
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatalf("enable: %v", err)
	}
	mustState(t, m, "ext.a", Enabled)
	if err := m.Disable(ctx, "ext.a"); err != nil {
		t.Fatalf("disable: %v", err)
	}
	mustState(t, m, "ext.a", Disabled)
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if _, err := m.Uninstall(ctx, "ext.a", false); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	mustState(t, m, "ext.a", Absent)
	if got := len(m.List()); got != 0 {
		t.Fatalf("registry has %d entries after uninstall, want 0", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"enable:ext.a", "disable:ext.a", "enable:ext.a", "disable:ext.a"}
	if len(order) != len(want) {
		t.Fatalf("hook order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("hook order = %v, want %v", order, want)
		}
	}
}

func TestManagerRejectsIllegalTransitionsWithoutChangingState(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})

	if err := m.Enable(ctx, "ext.a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enable of absent component: got %v, want ErrNotFound", err)
	}
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Disable(ctx, "ext.a"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("disable of installed component: got %v, want ErrInvalidTransition", err)
	}
	mustState(t, m, "ext.a", Installed)
	if _, err := m.Install(ctx, opts("ext.a")); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("double install: got %v, want ErrInvalidTransition", err)
	}
	if err := m.Disable(ctx, "ext.a"); ErrorCode(err) != "ERR_INVALID_STATE" {
		t.Fatalf("ErrorCode(invalid transition) = %q, want ERR_INVALID_STATE", ErrorCode(err))
	}
	if _, err := m.Install(ctx, InstallOptions{Runtime: "inproc"}); !errors.Is(err, ErrNoID) {
		t.Fatalf("install without id: got %v, want ErrNoID", err)
	}
}

func TestManagerRefusesReservedWasmRuntime(t *testing.T) {
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	o := opts("ext.a")
	o.Runtime = RuntimeWasm
	if _, err := m.Install(context.Background(), o); !errors.Is(err, ErrUnsupportedRuntime) {
		t.Fatalf("runtime=wasm: got %v, want ErrUnsupportedRuntime", err)
	}
	mustState(t, m, "ext.a", Absent)
}

func TestManagerRefusesHardDependency(t *testing.T) {
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	o := opts("ext.a")
	o.Requires = []Dependency{{ID: "ext.b", Version: ">=1.0.0"}}
	if _, err := m.Install(context.Background(), o); !errors.Is(err, ErrHardDependency) {
		t.Fatalf("hard dependency: got %v, want ErrHardDependency", err)
	}
	mustState(t, m, "ext.a", Absent)
}

// A component whose spec.host window excludes this host is refused at install
// (ERR_HOST_INCOMPATIBLE) and never registered; a malformed window is a
// manifest failure; an unknown host identity ("dev") does not brick installs.
func TestInstallChecksHostWindow(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{}, WithHostVersion("4.1.0"))

	ok := opts("ext.ok")
	ok.HostWindow = ">=3.2.0 <5.0.0"
	if _, err := m.Install(ctx, ok); err != nil {
		t.Fatalf("compatible window rejected: %v", err)
	}
	mustState(t, m, "ext.ok", Installed)

	outside := opts("ext.outside")
	outside.HostWindow = ">=5.0.0"
	_, err := m.Install(ctx, outside)
	if !errors.Is(err, ErrHostIncompatible) || ErrorCode(err) != "ERR_HOST_INCOMPATIBLE" {
		t.Fatalf("outside window: got %v (code %q), want ErrHostIncompatible/ERR_HOST_INCOMPATIBLE", err, ErrorCode(err))
	}
	mustState(t, m, "ext.outside", Absent)

	bad := opts("ext.bad")
	bad.HostWindow = ">=five"
	_, err = m.Install(ctx, bad)
	if !errors.Is(err, ErrInvalidManifest) || ErrorCode(err) != "ERR_MANIFEST_INVALID" {
		t.Fatalf("malformed window: got %v (code %q), want ErrInvalidManifest/ERR_MANIFEST_INVALID", err, ErrorCode(err))
	}
	mustState(t, m, "ext.bad", Absent)

	for _, hv := range []string{"", "dev"} {
		m2 := NewManager(&MemoryStore{}, nil, Hooks{}, WithHostVersion(hv))
		if _, err := m2.Install(ctx, outside); err != nil {
			t.Fatalf("host version %q: %v (want the check skipped)", hv, err)
		}
	}
}

func TestManagerRefusesDependencyCycle(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	a := opts("ext.a")
	a.Requires = []Dependency{soft("ext.b")}
	b := opts("ext.b")
	b.Requires = []Dependency{soft("ext.c")}
	c := opts("ext.c")
	c.Requires = []Dependency{soft("ext.a")}
	if _, err := m.Install(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, c); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("cycle: got %v, want ErrDependencyCycle", err)
	}
	mustState(t, m, "ext.c", Absent)

	self := opts("ext.self")
	self.Requires = []Dependency{soft("ext.self")}
	if _, err := m.Install(ctx, self); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("self dependency: got %v, want ErrDependencyCycle", err)
	}
}

func TestSoftDependencyMissingDegradesAndResolvesLater(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	a := opts("ext.a")
	a.Requires = []Dependency{soft("ext.b")}
	unsatisfied, err := m.Install(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(unsatisfied) != 1 || unsatisfied[0] != "ext.b" {
		t.Fatalf("unsatisfied = %v, want [ext.b]", unsatisfied)
	}
	// A missing soft dependency never blocks enabling.
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatalf("enable with missing soft dependency: %v", err)
	}
	if _, err := m.Install(ctx, opts("ext.b")); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.Get("ext.a"); len(s.Unsatisfied) != 0 {
		t.Fatalf("unsatisfied after the dependency arrived = %v, want empty", s.Unsatisfied)
	}
	if _, err := m.Uninstall(ctx, "ext.b", false); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.Get("ext.a"); len(s.Unsatisfied) != 1 {
		t.Fatalf("unsatisfied after the dependency left = %v, want one entry", s.Unsatisfied)
	}
}

func TestUninstallEnforcesRequiresNoActiveConnection(t *testing.T) {
	ctx := context.Background()
	active := 2
	m := NewManager(&MemoryStore{}, nil, Hooks{ActiveConnections: func(string) int { return active }})
	o := opts("ext.a")
	o.RequiresNoActiveConnection = true
	if _, err := m.Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Uninstall(ctx, "ext.a", true); !errors.Is(err, ErrActiveConnections) {
		t.Fatalf("uninstall with active connections: got %v, want ErrActiveConnections", err)
	}
	mustState(t, m, "ext.a", Enabled) // nothing was detached
	active = 0
	if _, err := m.Uninstall(ctx, "ext.a", true); err != nil {
		t.Fatalf("uninstall after connections closed: %v", err)
	}
	mustState(t, m, "ext.a", Absent)
}

func TestUninstallRefusesWhileReferenced(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	release, err := m.Acquire("ext.a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Uninstall(ctx, "ext.a", false); !errors.Is(err, ErrInUse) {
		t.Fatalf("uninstall with in-flight call: got %v, want ErrInUse", err)
	}
	mustState(t, m, "ext.a", Disabled) // entrypoints detached, registration kept
	release()
	release() // releasing twice must not underflow
	if _, err := m.Uninstall(ctx, "ext.a", false); err != nil {
		t.Fatalf("uninstall after release: %v", err)
	}
	mustState(t, m, "ext.a", Absent)
}

func TestUninstallExportsDataAndKeepsEntryOnExportFailure(t *testing.T) {
	ctx := context.Background()
	fail := true
	m := NewManager(&MemoryStore{}, nil, Hooks{Export: func(_ context.Context, id string) (string, error) {
		if fail {
			return "", errors.New("disk full")
		}
		return "catalog://" + id, nil
	}})
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Uninstall(ctx, "ext.a", true); err == nil {
		t.Fatal("uninstall with failing export succeeded; want error")
	}
	mustState(t, m, "ext.a", Disabled)
	fail = false
	ref, err := m.Uninstall(ctx, "ext.a", true)
	if err != nil || ref != "catalog://ext.a" {
		t.Fatalf("uninstall = %q, %v; want catalog://ext.a", ref, err)
	}
	mustState(t, m, "ext.a", Absent)
	if got := m.broker.Declared("ext.a"); len(got) != 0 {
		t.Fatalf("permissions declared after uninstall = %v, want none", got)
	}
}

func TestUninstallLeavesNoResidue(t *testing.T) {
	ctx := context.Background()
	points := NewPoints()
	m := NewManager(&MemoryStore{}, nil, Hooks{
		Enable:  func(_ context.Context, id string) error { return points.Attach(id, KindUISkin, skin{id}) },
		Disable: func(_ context.Context, id string) error { points.Detach(id); return nil },
	})
	points.Bind(m)
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if points.Len() != 1 {
		t.Fatalf("entrypoints attached = %d, want 1", points.Len())
	}
	if _, err := m.Uninstall(ctx, "ext.a", false); err != nil {
		t.Fatal(err)
	}
	if n := points.DetachAll(); n != 0 {
		t.Fatalf("registry residue after uninstall = %d entrypoints, want 0", n)
	}
	if len(m.List()) != 0 {
		t.Fatalf("registry residue after uninstall = %d components", len(m.List()))
	}
	if err := m.Permission("ext.a", "net:db"); !errors.Is(err, ErrNotPermitted) {
		t.Fatalf("permission after uninstall: got %v, want ErrNotPermitted", err)
	}
}

func TestConcurrentLifecycleIsSerialized(t *testing.T) {
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	m := NewManager(&MemoryStore{}, nil, Hooks{Disable: func(context.Context, string) error {
		close(entered)
		<-release
		return nil
	}})
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Disable(ctx, "ext.a") }()
	<-entered
	for _, op := range []func() error{
		func() error { return m.Enable(ctx, "ext.a") },
		func() error { _, err := m.Uninstall(ctx, "ext.a", false); return err },
		func() error { return m.Disable(ctx, "ext.a") },
	} {
		if err := op(); !errors.Is(err, ErrBusy) {
			t.Errorf("operation during an in-flight transition: got %v, want ErrBusy", err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("in-flight disable: %v", err)
	}
	mustState(t, m, "ext.a", Disabled)
}

func TestRollbackUndoesLastStep(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rollback(ctx, "ext.a"); err != nil {
		t.Fatalf("rollback enabled: %v", err)
	}
	mustState(t, m, "ext.a", Installed)
	if _, err := m.Rollback(ctx, "ext.a"); err != nil {
		t.Fatalf("rollback installed: %v", err)
	}
	mustState(t, m, "ext.a", Absent)
}

func TestRestoreReplaysSavedState(t *testing.T) {
	ctx := context.Background()
	store := &FileStore{Path: filepath.Join(t.TempDir(), "registry.json")}
	m := NewManager(store, nil, Hooks{})
	b := opts("ext.b")
	b.RequiresNoActiveConnection = true
	b.Requires = []Dependency{soft("ext.a")}
	for _, o := range []InstallOptions{opts("ext.a"), b} {
		if _, err := m.Install(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "ext.b"); err != nil {
		t.Fatal(err)
	}
	if err := m.Disable(ctx, "ext.b"); err != nil {
		t.Fatal(err)
	}

	// ext.a fails to come back: it must be restored Disabled, not left claiming Enabled.
	restored := NewManager(store, nil, Hooks{Enable: func(context.Context, string) error {
		return errors.New("entrypoint unavailable")
	}})
	if err := restored.Restore(ctx); err != nil {
		t.Fatalf("restore: %v", err)
	}
	mustState(t, restored, "ext.a", Disabled)
	mustState(t, restored, "ext.b", Disabled)

	ok := NewManager(store, nil, Hooks{})
	if err := ok.Restore(ctx); err != nil {
		t.Fatalf("second restore: %v", err)
	}
	mustState(t, ok, "ext.a", Disabled)
	mustState(t, ok, "ext.b", Disabled)
	if err := ok.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	mustState(t, ok, "ext.a", Enabled)
}

func TestFileStoreSurvivesMissingAndUnchangedWrites(t *testing.T) {
	ctx := context.Background()
	s := &FileStore{Path: filepath.Join(t.TempDir(), "nested", "registry.json")}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if recs, err := s.Load(ctx); err != nil || len(recs) != 0 {
		t.Fatalf("Load of missing file = %v, %v; want empty", recs, err)
	}
	in := []Record{{ID: "ext.a", State: Installed}}
	if err := s.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	before := modTime(s.Path)
	if err := s.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	if modTime(s.Path) != before {
		t.Fatal("unchanged record set rewrote the file")
	}
	out, err := s.Load(ctx)
	if err != nil || len(out) != 1 || out[0].ID != "ext.a" || out[0].State != Installed {
		t.Fatalf("Load = %+v, %v; want the saved record", out, err)
	}
}

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		panic(err)
	}
	return st.ModTime()
}

func TestSatisfiesHost(t *testing.T) {
	cases := []struct {
		host, window string
		want         bool
		wantErr      bool
	}{
		{"3.2.1", ">=3.2.0 <5.0.0", true, false},
		{"5.0.0", ">=3.2.0 <5.0.0", false, false},
		{"3.2.0", ">=3.2.0", true, false},
		{"3.1.9", ">=3.2.0", false, false},
		{"1.4.2", "^1.2.0", true, false},
		{"2.0.0", "^1.2.0", false, false},
		{"0.2.5", "~0.2.3", true, false},
		{"0.3.0", "~0.2.3", false, false},
		{"1.2.3", "=1.2.3", true, false},
		{"1.2.3", "", false, false}, // no comparator: never matches
		{"1.2.3", "3.2.0..5.0.0", false, true},
		{"1.2", ">=1.0.0", false, true},
		{"1.0.0-beta.2", ">=1.0.0-alpha", true, false},
		{"1.0.0", ">=1.0.0-alpha", true, false},
	}
	for _, c := range cases {
		got, err := SatisfiesHost(c.host, c.window)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("SatisfiesHost(%q, %q) = %v, %v; want %v, err=%v", c.host, c.window, got, err, c.want, c.wantErr)
		}
	}
}

type skin struct{ id string }

func (s skin) Name() string             { return s.id }
func (s skin) Theme() map[string]string { return map[string]string{} }

func TestPointsAttachDetach(t *testing.T) {
	ctx := context.Background()
	m := NewManager(&MemoryStore{}, nil, Hooks{})
	p := NewPoints()
	if err := p.Attach("ext.a", KindUISkin, skin{"a"}); !errors.Is(err, ErrNotRegistered) {
		t.Fatalf("attach before bind: got %v, want ErrNotRegistered", err)
	}
	p.Bind(m)
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := p.Attach("ext.a", KindUISkin, skin{"a"}); !errors.Is(err, ErrNotRegistered) {
		t.Fatalf("attach of an installed (not enabled) component: got %v, want ErrNotRegistered", err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	if err := p.Attach("ext.a", KindUISkin, struct{}{}); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("wrong interface: got %v, want ErrWrongKind", err)
	}
	if err := p.Attach("ext.a", KindUISkin, skin{"a"}); err != nil {
		t.Fatal(err)
	}
	if n := len(p.UISkins()); n != 1 || p.UISkins()[0].Name() != "a" {
		t.Fatalf("UISkins = %d entries, want the attached skin", n)
	}
	if n := p.Detach("ext.a"); n != 1 {
		t.Fatalf("Detach = %d, want 1", n)
	}
	if p.Len() != 0 {
		t.Fatalf("Len after detach = %d, want 0", p.Len())
	}
}

// MarkDisabled brings an installed component up Disabled without hooks; it is
// how a saved choice is restored at startup.
func TestMarkDisabled(t *testing.T) {
	ctx := context.Background()
	var hooks int
	m := NewManager(&MemoryStore{}, nil, Hooks{
		Enable:  func(context.Context, string) error { hooks++; return nil },
		Disable: func(context.Context, string) error { hooks++; return nil },
	})
	if _, err := m.Install(ctx, opts("ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkDisabled(ctx, "ext.a"); err != nil {
		t.Fatalf("mark disabled: %v", err)
	}
	mustState(t, m, "ext.a", Disabled)
	if hooks != 0 {
		t.Fatalf("MarkDisabled ran %d hooks, want 0", hooks)
	}
	if err := m.MarkDisabled(ctx, "ext.a"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second mark: got %v, want ErrInvalidTransition", err)
	}
	if err := m.MarkDisabled(ctx, "ext.missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown component: got %v, want ErrNotFound", err)
	}
	if err := m.Enable(ctx, "ext.a"); err != nil {
		t.Fatal(err)
	}
	mustState(t, m, "ext.a", Enabled)
}
