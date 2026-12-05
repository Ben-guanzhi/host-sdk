package host_sdk_test

// ADR-001 / roadmap P2 T2.5 — claims the host makes about optional components.
// A red test here blocks merging: it means the dependency direction or the
// permission model of ADR-001 is broken.

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/extension"
)

const extensionPath = "github.com/Ben-guanzhi/host-sdk/extension"

// goFiles returns every .go file under root, calling keep to decide whether a
// file counts.
func goFiles(t *testing.T, root string, keep func(path string) bool) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || !keep(path) {
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func importsOf(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// R8: no core package may import the extension package. Test files are
// exempt: they are the only legitimate consumers inside this module.
func TestCoreDoesNotImportExtensionPackage(t *testing.T) {
	root := "."
	files := goFiles(t, root, func(p string) bool {
		return !strings.HasSuffix(p, "_test.go") && !strings.Contains(filepath.ToSlash(p), "/extension/")
	})
	for _, f := range files {
		for _, imp := range importsOf(t, f) {
			if imp == extensionPath || strings.HasPrefix(imp, extensionPath+"/") {
				t.Errorf("%s imports %s: core must not depend on optional components (ADR-001 R8)", filepath.ToSlash(f), imp)
			}
		}
	}
}

// No local replace directives: components may only reach the core through a
// versioned require (AGENTS.md rule 1).
func TestGoModHasNoLocalReplace(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	inBlock := false
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		switch {
		case strings.HasPrefix(line, "replace ("):
			inBlock = true
		case inBlock && line == ")":
			inBlock = false
		case strings.HasPrefix(line, "replace ") || inBlock:
			fields := strings.Fields(strings.TrimPrefix(line, "replace"))
			for _, f := range fields {
				if strings.HasPrefix(f, "./") || strings.HasPrefix(f, "../") || filepath.IsAbs(f) {
					t.Errorf("go.mod:%d: local replace %q", n+1, line)
				}
			}
		}
	}
}

// The permission broker never grants more than a component declared.
func TestPermissionsNeverExceedDeclaration(t *testing.T) {
	b := extension.NewBroker(extension.BrokerOptions{})
	b.Declare("ext.a", []string{"net:db"})
	if err := b.Require("ext.a", "net:db"); err != nil {
		t.Fatalf("declared permission denied: %v", err)
	}
	for _, p := range []string{"net:mcp", "net:general", "fs:read-config", "fs:write-data", "process:spawn", "env:read", "ui:clipboard", "ui:notify", ""} {
		if err := b.Require("ext.a", p); err == nil {
			t.Errorf("undeclared permission %q was granted", p)
		}
	}
}

// The dependency graph of registered components stays acyclic.
func TestDependencyGraphHasNoCycle(t *testing.T) {
	m := extension.NewManager(nil, nil, extension.Hooks{})
	install := func(id string, requires ...string) error {
		deps := make([]extension.Dependency, 0, len(requires))
		for _, r := range requires {
			deps = append(deps, extension.Dependency{ID: r, Version: ">=1.0.0", Optional: true})
		}
		_, err := m.Install(t.Context(), extension.InstallOptions{ID: id, Runtime: "inproc", Requires: deps})
		return err
	}
	for _, step := range []struct {
		id       string
		requires []string
	}{
		{"ext.a", []string{"ext.b"}},
		{"ext.b", []string{"ext.c"}},
	} {
		if err := install(step.id, step.requires...); err != nil {
			t.Fatalf("install %s: %v", step.id, err)
		}
	}
	if err := install("ext.c", "ext.a"); err == nil {
		t.Fatal("closing the cycle a → b → c → a was accepted")
	}
}

// Go's -buildmode=plugin is forbidden (ADR-001 §1.2): Windows support is poor
// and it couples plugin and host to the exact Go version.
func TestNoBuildmodePlugin(t *testing.T) {
	root := "."
	files := goFiles(t, root, func(p string) bool { return !strings.HasSuffix(p, "_test.go") })
	for _, ext := range []string{"yml", "yaml", "ps1", "sh", "mk", "mod"} {
		files = append(files, goFiles(t, root, func(p string) bool {
			return !strings.HasSuffix(p, "_test.go") && strings.HasSuffix(p, "."+ext)
		})...)
	}
	files = append(files, "Makefile")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "-buildmode=plugin") {
			t.Errorf("%s uses -buildmode=plugin", filepath.ToSlash(f))
		}
	}
}
