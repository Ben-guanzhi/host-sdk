// Package extension implements the host-side runtime for optional components
// (ADR-001 R7): extension (built in, can be disabled), plugin (out-of-process
// sidecar) and tool (external process, registered only).
//
// The package deliberately holds no business logic. It provides:
//
//   - the lifecycle state machine absent → installed → enabled ⇄ disabled
//     (state.go);
//   - a deny-by-default permission broker (permission.go);
//   - a registry with the uninstall sequence, soft-dependency resolution and
//     serialized lifecycle transitions (manager.go);
//   - the ten extension-point interfaces and their registry (points.go);
//   - host-window matching (version.go).
//
// The manifest contract itself lives in workspace-spec
// (schema/extension-manifest.schema.json + proto/extension/v1). Loading a
// manifest file is done by the spec-typed loader once the spec module that
// carries ExtensionManifest is published; this package only consumes the
// fields it needs, as plain values, so nothing here mirrors the contract.
//
// Dependency direction (ADR-001 R8): no other package of host-sdk may import
// this one; extension_claims_test.go at the module root enforces it.
package extension
