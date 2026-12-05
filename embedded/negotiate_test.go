package embedded

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Ben-guanzhi/dbcore/sqlrisk"
	"github.com/Ben-guanzhi/host-sdk/driverregistry"
)

func TestValidateDescriptorAcceptsContractFixture(t *testing.T) {
	if err := ValidateDescriptor(goodDescriptor(), 1, true); err != nil {
		t.Fatalf("good descriptor rejected: %v", err)
	}
}

func TestValidateDescriptorVersionGate(t *testing.T) {
	// conformance/embedded-abi.json: hostAbi=2 vs libAbi=1 -> mismatch.
	if err := ValidateDescriptor(goodDescriptor(), 2, true); !errors.Is(err, ErrABIMismatchSentinel) {
		t.Fatalf("host-too-new: want ABI mismatch, got %v", err)
	}
	// lib{abi:2,min:2} vs host=1 -> mismatch (library too new).
	d := goodDescriptor()
	d.Header.ABIVersion = 2
	d.Header.MinABIVersion = 2
	if err := ValidateDescriptor(d, 1, true); !errors.Is(err, ErrABIMismatchSentinel) {
		t.Fatalf("lib-too-new: want ABI mismatch, got %v", err)
	}
	// Within [min,abi] is accepted.
	d.Header.MinABIVersion = 1
	if err := ValidateDescriptor(d, 1, true); err != nil {
		t.Fatalf("host at lower bound: %v", err)
	}
	// Zero host version uses the default.
	if err := ValidateDescriptor(goodDescriptor(), 0, true); err != nil {
		t.Fatalf("default host version: %v", err)
	}
}

func TestValidateDescriptorCapabilityRevision(t *testing.T) {
	d := goodDescriptor()
	d.Header.CapabilityRevision = "drifted-digest"
	if err := ValidateDescriptor(d, 1, true); !errors.Is(err, ErrABIMismatchSentinel) {
		t.Fatalf("strict revision: want mismatch, got %v", err)
	}
	// Opt-out reports but does not gate.
	if err := ValidateDescriptor(d, 1, false); err != nil {
		t.Fatalf("non-strict revision: %v", err)
	}
}

func TestValidateDescriptorRejectsBadExports(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Descriptor)
		want   error
	}{
		{"missing symbol", func(d *Descriptor) { d.Exports = d.Exports[1:] }, ErrUnknownSymbolSentinel},
		{"wrong signature", func(d *Descriptor) { d.Exports[0].Signature = "(ptr)->ptr" }, ErrUnknownSymbolSentinel},
		{"not pure", func(d *Descriptor) { d.Exports[0].Pure = false }, ErrCapabilityNotPureSentinel},
		{"empty memory contract", func(d *Descriptor) { d.Memory = MemoryContract{} }, &ABIErrorValue{Code: ErrInternal}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := goodDescriptor()
			tc.mutate(&d)
			err := ValidateDescriptor(d, 1, true)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestDescriptorTargetMirrorsL0Enum(t *testing.T) {
	// Identity with workspace-spec/gen/go/spec.EmbeddedTarget is a contract;
	// pin the numeric values so a future drift is caught here.
	want := map[DescriptorTarget]int32{
		TargetUnspecified: 0, TargetInTree: 1, TargetSidecar: 2, TargetCGO: 3, TargetWASM: 4,
	}
	for got, w := range want {
		if int32(got) != w {
			t.Errorf("target %s = %d, want %d", got, int32(got), w)
		}
	}
	if s, err := NormaliseSource(TargetInTree); err != nil || s != driverregistry.SourceInTree {
		t.Fatalf("in-tree: %s,%v", s, err)
	}
	if s, err := NormaliseSource(TargetSidecar); err != nil || s != driverregistry.SourceSidecar {
		t.Fatalf("sidecar: %s,%v", s, err)
	}
	if s, err := NormaliseSource(TargetCGO); err != nil || s != "embedded" {
		t.Fatalf("cgo: %s,%v", s, err)
	}
	if _, err := NormaliseSource(TargetUnspecified); err == nil {
		t.Fatal("unspecified target must be rejected")
	}
}

func TestABIErrorIsByCode(t *testing.T) {
	got := &ABIErrorValue{Code: ErrABIMismatch, Message: "contextual detail"}
	if !errors.Is(got, ErrABIMismatchSentinel) {
		t.Fatal("errors.Is must match by code, not identity")
	}
	if errors.Is(got, ErrEmbeddedUnavailable) {
		t.Fatal("unrelated code must not match")
	}
}

func TestInProcessComparisonShape(t *testing.T) {
	// Guard the fixture: both sides marshal the same dbcore result shape.
	raw, err := inProcessCall(CapSQLRisk, []byte(`{"sql":"DELETE FROM users"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(sqlrisk.Assess("DELETE FROM users"))
	var wantMap map[string]any
	_ = json.Unmarshal(want, &wantMap)
	if !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("fixture diverged: got %v want %v", got, wantMap)
	}
}
