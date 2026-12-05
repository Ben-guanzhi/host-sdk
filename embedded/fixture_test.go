package embedded

import (
	"context"
	"encoding/json"
	"fmt"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// ---- fake driver (same shape as driverregistry's test fake) ----

type fakeDriver struct{ kind dscore.DatabaseKind }

func (f *fakeDriver) Kind() dscore.DatabaseKind       { return f.kind }
func (f *fakeDriver) Ping(context.Context) error      { return nil }
func (f *fakeDriver) Close() error                    { return nil }
func (f *fakeDriver) AsSQL() (dscore.SQLDriver, bool) { return nil, false }
func (f *fakeDriver) AsKV() (dscore.KVDriver, bool)   { return nil, false }

// ---- fake embedded library ----

// fakeLibrary implements Library with a configurable handshake. Call results
// are produced by inProcessCall, so parity with dbcore is directly testable.
type fakeLibrary struct {
	desc    Descriptor
	handErr error
	callErr error
	calls   []string
	handles int
}

func newFakeLibrary() *fakeLibrary {
	return &fakeLibrary{desc: goodDescriptor()}
}

func goodDescriptor() Descriptor {
	return Descriptor{
		Header: Header{
			ABIVersion:         1,
			MinABIVersion:      1,
			TargetTriple:       "x86_64-windows-gnu",
			CapabilityRevision: ExpectedCapabilityRevision,
		},
		Exports: append([]Export(nil), ExpectedExports...),
		Memory: MemoryContract{
			Ownership:        "caller-alloc | caller-free",
			Encoding:         "UTF-8 JSON",
			MaxRequestBytes:  1 << 20,
			MaxResponseBytes: 1 << 20,
		},
	}
}

func (f *fakeLibrary) Handshake(_ context.Context, _ Header) (Descriptor, error) {
	f.handles++
	if f.handErr != nil {
		return Descriptor{}, f.handErr
	}
	return f.desc, nil
}

func (f *fakeLibrary) Call(_ context.Context, capability string, request []byte) ([]byte, error) {
	f.calls = append(f.calls, capability)
	if f.callErr != nil {
		return nil, f.callErr
	}
	return inProcessCall(capability, request)
}

// ---- wire-shaped capability fixtures (mirror dbcore's sidecar bridge) ----

type sqlRequest struct {
	SQL string `json:"sql"`
}

type sqlFormatResponse struct {
	SQL string `json:"sql"`
}

type maskRequest struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

type maskResponse struct {
	Rows [][]any `json:"rows"`
}

// inProcessCall is the reference implementation: it invokes the exact same
// dbcore pure capability functions the in-process (tree-in) product path uses.
// The embedded library's fake routes through it, so the parity assertion is
// "wire JSON → dbcore → wire JSON" on both sides, field by field.
func inProcessCall(capability string, request []byte) ([]byte, error) {
	switch capability {
	case CapSQLFormat:
		var req sqlRequest
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		return json.Marshal(sqlFormatResponse{SQL: sqlformat.Format(req.SQL)})
	case CapSQLRisk:
		var req sqlRequest
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		return json.Marshal(sqlrisk.Assess(req.SQL))
	case CapMasking:
		var req maskRequest
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		pol := masking.Default()
		out := make([][]any, 0, len(req.Rows))
		for _, row := range req.Rows {
			out = append(out, pol.RowInterface(req.Columns, row))
		}
		return json.Marshal(maskResponse{Rows: out})
	case CapSchemaDiff:
		return inProcessSchemaDiff(request)
	default:
		return nil, fmt.Errorf("unknown capability %q", capability)
	}
}

type schemaDiffRequest struct {
	Source json.RawMessage `json:"source"`
	Target json.RawMessage `json:"target"`
}

func inProcessSchemaDiff(request []byte) ([]byte, error) {
	var req schemaDiffRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	var src, tgt schemadiff.Snapshot
	if err := json.Unmarshal(req.Source, &src); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(req.Target, &tgt); err != nil {
		return nil, err
	}
	return json.Marshal(schemadiff.Diff(&src, &tgt, schemadiff.Options{}))
}
