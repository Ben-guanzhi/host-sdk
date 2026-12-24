package extension

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"
)

const validManifest = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "extension",
  "metadata": {"id": "com.bengz.ext.export", "name": "Export", "version": "1.0.0", "vendor": "bengz", "license": "MIT"},
  "spec": {
    "host": ">=0.0.0",
    "runtime": "inproc",
    "entrypoints": [{"type": "exporter", "id": "exporter", "impl": "inproc:github.com/x/export#New"}],
    "permissions": ["net:db", "fs:read-config"],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": true}
  }
}`

func load(t *testing.T, doc string) *spec.ExtensionManifest {
	t.Helper()
	m, err := LoadManifest([]byte(doc))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	return m
}

func TestLoadManifestConvertsLiteralsToGeneratedEnums(t *testing.T) {
	m := load(t, validManifest)
	if m.Kind != spec.EXTENSION_KIND_EXTENSION || m.Spec.Runtime != spec.EXTENSION_RUNTIME_INPROC {
		t.Fatalf("kind/runtime = %s/%s", m.Kind, m.Spec.Runtime)
	}
	if m.Spec.Host.VersionRange != ">=0.0.0" || m.Spec.Host.Protocol != spec.EXTENSION_PROTOCOL_UNSPECIFIED {
		t.Fatalf("host = %+v", m.Spec.Host)
	}
	if len(m.Spec.Entrypoints) != 1 || m.Spec.Entrypoints[0].Type != spec.ENTRYPOINT_TYPE_EXPORTER || m.Spec.Entrypoints[0].Impl != "inproc:github.com/x/export#New" {
		t.Fatalf("entrypoints = %+v", m.Spec.Entrypoints)
	}
	want := []spec.Permission{spec.PERMISSION_NET_DB, spec.PERMISSION_FS_READ_CONFIG}
	if !reflect.DeepEqual(m.Spec.Permissions, want) {
		t.Fatalf("permissions = %v, want %v", m.Spec.Permissions, want)
	}
	if m.Spec.Uninstall.DataPolicy != spec.DATA_POLICY_NO_USER_DATA || !m.Spec.Uninstall.RequiresNoActiveConnection {
		t.Fatalf("uninstall = %+v", m.Spec.Uninstall)
	}
}

func TestLoadManifestToolAndPluginLiterals(t *testing.T) {
	base := strings.Replace(validManifest, `"kind": "extension"`, `"kind": "tool"`, 1)
	base = strings.Replace(base, `"runtime": "inproc",`, `"runtime": "process",`, 1)
	base = strings.Replace(base, `"host": ">=0.0.0",`, `"host": ">=0.0.0", "protocol": "plugin/v3",`, 1)
	base = strings.Replace(base, "inproc:github.com/x/export#New", "process:bin/tool", 1)
	base = strings.Replace(base, `"no-user-data"`, `"export-then-delete"`, 1)
	m := load(t, base)
	if m.Kind != spec.EXTENSION_KIND_TOOL || m.Spec.Host.Protocol != spec.EXTENSION_PROTOCOL_PLUGIN_V3 {
		t.Fatalf("tool = %s, protocol = %s", m.Kind, m.Spec.Host.Protocol)
	}
	if m.Spec.Uninstall.DataPolicy != spec.DATA_POLICY_EXPORT_THEN_DELETE {
		t.Fatalf("dataPolicy = %s", m.Spec.Uninstall.DataPolicy)
	}
	for lit, want := range map[string]spec.ExtensionProtocol{
		"plugin/v2": spec.EXTENSION_PROTOCOL_PLUGIN_V2, "mcp": spec.EXTENSION_PROTOCOL_MCP,
		"lsp": spec.EXTENSION_PROTOCOL_LSP, "http-json": spec.EXTENSION_PROTOCOL_HTTP_JSON,
	} {
		if got := spec.ExtensionProtocol_value[lit]; got != want || spec.ExtensionProtocol_wire_name[want] != lit {
			t.Fatalf("protocol literal %q: value %s, back %q", lit, got, spec.ExtensionProtocol_wire_name[want])
		}
	}
}

func TestLoadManifestRejectsWhatTheSchemaRejects(t *testing.T) {
	cases := map[string]string{
		"not json":                 `{`,
		"unknown permission":       strings.Replace(validManifest, "net:db", "net:admin", 1),
		"missing uninstall":        strings.Replace(validManifest, `"uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": true}`, `"uninstall": {}`, 1),
		"unknown field":            strings.Replace(validManifest, `"license": "MIT"`, `"license": "MIT", "signature": "x"`, 1),
		"wasm runtime is refused":  strings.Replace(validManifest, `"kind": "extension"`, `"kind": "plugin"`, 1),
		"impl prefix must match":   strings.Replace(validManifest, "inproc:github.com", "process:github.com", 1),
		"extension must be inproc": strings.Replace(validManifest, `"runtime": "inproc"`, `"runtime": "process"`, 1),
	}
	for name, doc := range cases {
		if _, err := LoadManifest([]byte(doc)); err == nil {
			t.Errorf("%s: accepted, want rejected", name)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}

func TestLoadManifestRefusesWasm(t *testing.T) {
	// Schema-valid for kind=plugin: only the host's own refusal rejects it.
	doc := strings.Replace(validManifest, `"kind": "extension"`, `"kind": "plugin"`, 1)
	doc = strings.Replace(doc, `"runtime": "inproc"`, `"runtime": "wasm"`, 1)
	doc = strings.Replace(doc, "inproc:github.com/x/export#New", "wasm:module.wasm#New", 1)
	_, err := LoadManifest([]byte(doc))
	var me *ManifestError
	if err == nil || !errors.As(err, &me) || me.Path != "spec.runtime" {
		t.Fatalf("err = %v, want a ManifestError at spec.runtime", err)
	}
}

// A manifest the loader rejects maps to ERR_MANIFEST_INVALID (PROTOCOL-v3 §1),
// whether the failure is a schema violation, a refused runtime or bad JSON.
func TestErrorCodeMapsManifestLoaderErrors(t *testing.T) {
	wasm := strings.Replace(validManifest, `"kind": "extension"`, `"kind": "plugin"`, 1)
	wasm = strings.Replace(wasm, `"runtime": "inproc"`, `"runtime": "wasm"`, 1)
	schemaBad := strings.Replace(validManifest, "net:db", "net:admin", 1)
	for name, doc := range map[string]string{
		"not json":     `{`,
		"schema":       schemaBad,
		"wasm runtime": wasm,
	} {
		_, err := LoadManifest([]byte(doc))
		if err == nil {
			t.Fatalf("%s: LoadManifest accepted, want error", name)
		}
		if got := ErrorCode(err); got != "ERR_MANIFEST_INVALID" {
			t.Errorf("%s: ErrorCode(%v) = %q, want ERR_MANIFEST_INVALID", name, err, got)
		}
	}
	if got := ErrorCode(ErrNoID); got != "ERR_MANIFEST_INVALID" {
		t.Errorf("ErrorCode(ErrNoID) = %q, want ERR_MANIFEST_INVALID", got)
	}
}
