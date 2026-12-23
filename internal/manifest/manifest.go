// Package manifest is the neutral manifest-contract layer shared by the
// extension package (optional components) and the tools package (external
// tools). It owns the workspace-spec schema validation so no other package
// needs to import an optional component to validate a manifest (ADR-001 R8).
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrInvalidManifest is returned for a manifest that does not satisfy the
// workspace-spec manifest contract or names a runtime this host refuses.
var ErrInvalidManifest = errors.New("manifest: invalid manifest")

// ManifestError says where a manifest failed validation or conversion.
type ManifestError struct {
	Path   string
	Detail string
}

func (e *ManifestError) Error() string {
	return "manifest: invalid manifest: " + e.Path + ": " + e.Detail
}

const schemaName = "extension-manifest.schema.json"

var (
	schemaOnce sync.Once
	schema     *jsonschema.Schema
	schemaErr  error
)

// schemaValidator compiles the schema embedded in the generated bindings, so
// the loader validates against the contract itself rather than a copy. It is
// never nil when LoadManifest succeeds.
func schemaValidator() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc := spec.EmbeddedSchema(schemaName)
		if doc == "" {
			schemaErr = fmt.Errorf("embedded schema %s is missing", schemaName)
			return
		}
		var parsed any
		if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource(schemaName, parsed); err != nil {
			schemaErr = err
			return
		}
		schema, schemaErr = c.Compile(schemaName)
	})
	return schema, schemaErr
}

// wire is the manifest as written on disk: camelCase fields and enum literals
// ("net:db"), the form the schema describes.
type wire struct {
	APIVersion string                 `json:"apiVersion"`
	Kind       string                 `json:"kind"`
	Metadata   spec.ExtensionMetadata `json:"metadata"`
	Spec       struct {
		Host        string `json:"host"`
		Runtime     string `json:"runtime"`
		Protocol    string `json:"protocol"`
		Entrypoints []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Impl string `json:"impl"`
		} `json:"entrypoints"`
		Permissions []string `json:"permissions"`
		Requires    []struct {
			ID       string `json:"id"`
			Version  string `json:"version"`
			Optional bool   `json:"optional"`
		} `json:"requires"`
		Uninstall struct {
			DataPolicy                 string `json:"dataPolicy"`
			RequiresNoActiveConnection bool   `json:"requiresNoActiveConnection"`
		} `json:"uninstall"`
	} `json:"spec"`
}

// LoadManifest validates a manifest against the embedded workspace-spec schema
// and returns it as the generated type. Enum literals are converted through
// the tables the bindings generate, so no value is spelled twice here. The
// two declared relocations of the contract (schema spec.host and spec.protocol
// both live under proto spec.host) are undone here.
func LoadManifest(data []byte) (*spec.ExtensionManifest, error) {
	s, err := schemaValidator()
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("%w: not JSON: %w", ErrInvalidManifest, err)
	}
	if err := s.Validate(v); err != nil {
		return nil, &ManifestError{Path: ".", Detail: err.Error()}
	}
	// A field the schema knows but this struct does not is a contract change
	// the bindings have not been regenerated for; refuse instead of dropping it.
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var w wire
	if err := dec.Decode(&w); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}

	m := &spec.ExtensionManifest{ApiVersion: w.APIVersion, Metadata: w.Metadata}
	if m.Kind, err = enumOf(spec.ExtensionKind_value, w.Kind, "kind"); err != nil {
		return nil, err
	}
	if m.Spec.Runtime, err = enumOf(spec.ExtensionRuntime_value, w.Spec.Runtime, "spec.runtime"); err != nil {
		return nil, err
	}
	if m.Spec.Runtime == spec.EXTENSION_RUNTIME_WASM {
		// Reserved value: no WASM plugin host is built (v5 #9), every host refuses it.
		return nil, &ManifestError{Path: "spec.runtime", Detail: "runtime \"wasm\" is reserved and not supported by this host"}
	}
	m.Spec.Host = spec.HostConstraint{VersionRange: w.Spec.Host}
	if w.Spec.Protocol != "" {
		if m.Spec.Host.Protocol, err = enumOf(spec.ExtensionProtocol_value, w.Spec.Protocol, "spec.protocol"); err != nil {
			return nil, err
		}
	}
	for i, e := range w.Spec.Entrypoints {
		kind, err := enumOf(spec.EntrypointType_value, e.Type, fmt.Sprintf("spec.entrypoints[%d].type", i))
		if err != nil {
			return nil, err
		}
		m.Spec.Entrypoints = append(m.Spec.Entrypoints, spec.Entrypoint{Type: kind, Id: e.ID, Impl: e.Impl})
	}
	for i, p := range w.Spec.Permissions {
		perm, err := enumOf(spec.Permission_value, p, fmt.Sprintf("spec.permissions[%d]", i))
		if err != nil {
			return nil, err
		}
		m.Spec.Permissions = append(m.Spec.Permissions, perm)
	}
	for _, r := range w.Spec.Requires {
		m.Spec.Requires = append(m.Spec.Requires, spec.ExtensionRequires{Id: r.ID, Version: r.Version, Optional: r.Optional})
	}
	if m.Spec.Uninstall.DataPolicy, err = enumOf(spec.DataPolicy_value, w.Spec.Uninstall.DataPolicy, "spec.uninstall.dataPolicy"); err != nil {
		return nil, err
	}
	m.Spec.Uninstall.RequiresNoActiveConnection = w.Spec.Uninstall.RequiresNoActiveConnection
	return m, nil
}

// enumOf converts one wire literal to its generated enum value.
func enumOf[T ~int32](table map[string]T, literal, path string) (T, error) {
	v, ok := table[literal]
	if !ok {
		return 0, &ManifestError{Path: path, Detail: fmt.Sprintf("%q is not a contract value", literal)}
	}
	return v, nil
}

// enumFields is the set of enum types LoadManifest converts by hand.
var enumFields = map[reflect.Type]bool{
	reflect.TypeOf(spec.ExtensionKind(0)):     true,
	reflect.TypeOf(spec.ExtensionRuntime(0)):  true,
	reflect.TypeOf(spec.ExtensionProtocol(0)): true,
	reflect.TypeOf(spec.EntrypointType(0)):    true,
	reflect.TypeOf(spec.Permission(0)):        true,
	reflect.TypeOf(spec.DataPolicy(0)):        true,
}

// manifestEnums lists every enum type reachable from the generated manifest.
func manifestEnums() map[reflect.Type]bool {
	seen := map[reflect.Type]bool{}
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		switch t.Kind() {
		case reflect.Ptr, reflect.Slice:
			walk(t.Elem())
		case reflect.Struct:
			if seen[t] {
				return
			}
			seen[t] = true
			for i := 0; i < t.NumField(); i++ {
				walk(t.Field(i).Type)
			}
		case reflect.Int32:
			seen[t] = true
		}
	}
	walk(reflect.TypeOf(spec.ExtensionManifest{}))
	out := map[reflect.Type]bool{}
	for t := range seen {
		if t.Kind() == reflect.Int32 && t != reflect.TypeOf(int32(0)) {
			out[t] = true
		}
	}
	return out
}
