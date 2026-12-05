package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// Kind names an extension point of the manifest contract (roadmap §4.2). The
// string values are the contract's enum literals.
type Kind string

const (
	KindDialectProvider       Kind = "dialect-provider"
	KindCatalogObjectProvider Kind = "catalog-object-provider"
	KindConnectionOpener      Kind = "connection-opener"
	KindGridRenderer          Kind = "grid-renderer"
	KindCellEditor            Kind = "cell-editor"
	KindResultTransformer     Kind = "result-transformer"
	KindImporter              Kind = "importer"
	KindExporter              Kind = "exporter"
	KindSQLAction             Kind = "sql-action"
	KindEditorIntelligence    Kind = "editor-intelligence"
	KindAIToolProvider        Kind = "ai-tool-provider"
	KindUISkin                Kind = "ui-skin"
	KindPolicyEnforcer        Kind = "policy-enforcer"
	KindLogSink               Kind = "log-sink"
)

var kindNames = map[Kind]string{
	KindDialectProvider: "DialectProvider", KindCatalogObjectProvider: "CatalogObjectProvider",
	KindConnectionOpener: "ConnectionOpener", KindGridRenderer: "GridRenderer", KindCellEditor: "CellEditor",
	KindResultTransformer: "ResultTransformer", KindImporter: "Importer", KindExporter: "Exporter",
	KindSQLAction: "SQLAction", KindEditorIntelligence: "EditorIntelligence",
	KindAIToolProvider: "AIToolProvider", KindUISkin: "UISkin",
	KindPolicyEnforcer: "PolicyEnforcer", KindLogSink: "LogSink",
}

// Extension points. These interfaces are contracts only: they carry no logic,
// and the types they pass are plain data so no layer above learns about any
// engine.

// DialectProvider supplies engine quoting and parameter syntax.
type DialectProvider interface {
	Dialect() string
	QuoteIdent(name string) string
	Placeholder(index int) string
}

// ObjectRef locates one catalog object of a non-builtin kind.
type ObjectRef struct {
	Kind   string `json:"kind"`
	Schema string `json:"schema,omitempty"`
	Name   string `json:"name"`
}

// CatalogObjectProvider lists catalog objects the core reader does not know
// (packages, jobs, synonyms, ...).
type CatalogObjectProvider interface {
	ObjectKinds() []string
	ListObjects(ctx context.Context, schema, kind string) ([]ObjectRef, error)
}

// ConnectionOpener opens a connection for the URI schemes it declares.
type ConnectionOpener interface {
	Schemes() []string
	Open(ctx context.Context, dsn string) (io.Closer, error)
}

// Cell locates and carries one grid value.
type Cell struct {
	Column int    `json:"column"`
	Row    int    `json:"row"`
	Value  any    `json:"value"`
	Type   string `json:"type,omitempty"`
}

// GridRenderer renders a value for display.
type GridRenderer interface {
	Render(ctx context.Context, cell Cell) (string, error)
}

// CellEditor edits a value. ok is false when the user cancelled.
type CellEditor interface {
	Edit(ctx context.Context, cell Cell) (value any, ok bool, err error)
}

// Chunk is a language-neutral piece of a result set.
type Chunk struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// ResultTransformer rewrites a result chunk on its way to the grid.
type ResultTransformer interface {
	Transform(ctx context.Context, in Chunk) (Chunk, error)
}

// Importer exports or imports a chunk in the formats it declares.
type Importer interface {
	Formats() []string
	Import(ctx context.Context, format string, data []byte) (Chunk, error)
}

// Exporter is the other half of the importer / exporter extension point; the
// two are separately addressable in the manifest.
type Exporter interface {
	Formats() []string
	Export(ctx context.Context, format string, in Chunk) ([]byte, error)
}

// ActionDecl describes a named SQL action offered to the user.
type ActionDecl struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SQLAction runs a named action on SQL text or a selection (format, risk
// check, explain, generate).
type SQLAction interface {
	Actions() []ActionDecl
	Run(ctx context.Context, action string, args map[string]any) (Chunk, error)
}

// Diagnostic is one editor annotation.
type Diagnostic struct {
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

// EditorIntelligence adds language features to the SQL editor.
type EditorIntelligence interface {
	Diagnostics(ctx context.Context, language, text string) ([]Diagnostic, error)
}

// ToolDecl describes a tool offered to an AI agent.
type ToolDecl struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// AIToolProvider exposes tools an AI agent can call.
type AIToolProvider interface {
	Tools() []ToolDecl
	Invoke(ctx context.Context, tool string, args map[string]any) (any, error)
}

// UISkin supplies a named theme.
type UISkin interface {
	Name() string
	Theme() map[string]string
}

// Policy names a capability the host is about to exercise, e.g. "ai",
// "mcp", "plugins". Args carry what the policy needs to decide; nothing else.
type Policy struct {
	Capability string         `json:"capability"`
	Args       map[string]any `json:"args"`
}

// Decision is a policy's answer. When Allowed is false, Reason says what the
// user can do about it (a missing licence, an administrator's setting).
type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// PolicyEnforcer vets a host operation before it runs. It observes and
// vetoes; it never performs the operation itself.
type PolicyEnforcer interface {
	Policies() []string
	Check(ctx context.Context, p Policy) (Decision, error)
}

// LogRecord is one line of the application's log, before any redaction.
type LogRecord struct {
	Time    time.Time
	Level   string
	Message string
}

// LogSink receives every line the application logs. An absent or disabled
// sink leaves the host's default logging in place.
type LogSink interface {
	WriteLog(r LogRecord)
}

// ErrWrongKind is returned when an entrypoint does not implement the interface
// of the extension point it is attached to.
var ErrWrongKind = errors.New("extension: entrypoint does not implement the extension point")

// ErrNotRegistered is returned when attaching an entrypoint for a component
// the manager does not know, or that is not enabled.
var ErrNotRegistered = errors.New("extension: component is not registered and enabled")

// ErrDuplicateEntrypoint is returned when two components attach different
// implementations under the same entrypoint id.
var ErrDuplicateEntrypoint = errors.New("extension: entrypoint id already attached by another component")

// attached is one registered implementation.
type attached struct {
	owner string
	impl  any
}

// Points is the registry of attached entrypoints. Every entrypoint has the id
// it declares in its component's manifest, so the host can look it up by that
// id no matter which extension point it belongs to. The host attaches
// entrypoints from the Enable hook and detaches them from the Disable hook.
type Points struct {
	mu    sync.Mutex
	owner func(id string) (State, bool) // component state lookup, set through Bind
	by    map[Kind]map[string]attached  // kind -> entrypoint id -> implementation
}

// NewPoints returns an empty registry. Bind it to a manager before attaching.
func NewPoints() *Points {
	return &Points{by: make(map[Kind]map[string]attached)}
}

// Bind makes the registry consult mgr for component state. Attach refuses
// components that are not Enabled.
func (p *Points) Bind(mgr *Manager) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owner = func(id string) (State, bool) {
		s, ok := mgr.Get(id)
		return s.State, ok
	}
}

// Attach registers ep as the component's implementation of kind, under the
// entrypoint id "component". ep must implement the extension point's
// interface. Use AttachImpl for a concrete port shared by host and component.
func (p *Points) Attach(component string, kind Kind, ep any) error {
	if !implements(kind, ep) {
		return fmt.Errorf("%w: %s cannot be a %s", ErrWrongKind, component, kindNames[kind])
	}
	return p.AttachImpl(component, kind, component, ep)
}

// AttachImpl registers impl under an entrypoint id. The static type of impl is
// an agreement between the host and the component (the host asserts it to a
// port interface it defines); this registry only checks ownership and state.
// A component re-attaching its own entrypoint replaces it.
func (p *Points) AttachImpl(component string, kind Kind, entrypointID string, impl any) error {
	if entrypointID == "" {
		return fmt.Errorf("%w: entrypoint id is empty", ErrWrongKind)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owner == nil {
		return ErrNotRegistered
	}
	if state, ok := p.owner(component); !ok || state != Enabled {
		return fmt.Errorf("%w: %s", ErrNotRegistered, component)
	}
	if cur, ok := p.by[kind][entrypointID]; ok && cur.owner != component {
		return fmt.Errorf("%w: %s held by %s", ErrDuplicateEntrypoint, entrypointID, cur.owner)
	}
	if p.by[kind] == nil {
		p.by[kind] = make(map[string]attached)
	}
	p.by[kind][entrypointID] = attached{owner: component, impl: impl}
	return nil
}

// Entry returns the implementation attached under an entrypoint id.
func (p *Points) Entry(entrypointID string) (any, bool) {
	impl, _, ok := p.Lookup(entrypointID)
	return impl, ok
}

// Lookup returns the implementation attached under an entrypoint id together
// with the id of the component that owns it. The owner is what a caller needs
// to hold a reference for the duration of a call (Manager.Acquire).
func (p *Points) Lookup(entrypointID string) (impl any, owner string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, owners := range p.by {
		if a, found := owners[entrypointID]; found {
			return a.impl, a.owner, true
		}
	}
	return nil, "", false
}

// Detach removes every entrypoint owned by the component and returns how many
// were removed.
func (p *Points) Detach(component string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for kind, owners := range p.by {
		for id, a := range owners {
			if a.owner == component {
				delete(owners, id)
				n++
			}
		}
		if len(owners) == 0 {
			delete(p.by, kind)
		}
	}
	return n
}

// DetachAll clears the registry. It is the residue check for tests: after all
// components are gone the registry must be empty.
func (p *Points) DetachAll() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, owners := range p.by {
		n += len(owners)
	}
	p.by = make(map[Kind]map[string]attached)
	return n
}

// Len returns the number of attached entrypoints.
func (p *Points) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, owners := range p.by {
		n += len(owners)
	}
	return n
}

// list returns the attached implementations of kind ordered by entrypoint id.
func (p *Points) list(kind Kind) []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	owners := p.by[kind]
	ids := make([]string, 0, len(owners))
	for id := range owners {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, owners[id].impl)
	}
	return out
}

// implements reports whether ep satisfies the interface of kind.
func implements(kind Kind, ep any) bool {
	switch kind {
	case KindDialectProvider:
		_, ok := ep.(DialectProvider)
		return ok
	case KindCatalogObjectProvider:
		_, ok := ep.(CatalogObjectProvider)
		return ok
	case KindConnectionOpener:
		_, ok := ep.(ConnectionOpener)
		return ok
	case KindGridRenderer:
		_, ok := ep.(GridRenderer)
		return ok
	case KindCellEditor:
		_, ok := ep.(CellEditor)
		return ok
	case KindResultTransformer:
		_, ok := ep.(ResultTransformer)
		return ok
	case KindImporter:
		_, ok := ep.(Importer)
		return ok
	case KindExporter:
		_, ok := ep.(Exporter)
		return ok
	case KindSQLAction:
		_, ok := ep.(SQLAction)
		return ok
	case KindEditorIntelligence:
		_, ok := ep.(EditorIntelligence)
		return ok
	case KindAIToolProvider:
		_, ok := ep.(AIToolProvider)
		return ok
	case KindUISkin:
		_, ok := ep.(UISkin)
		return ok
	case KindPolicyEnforcer:
		_, ok := ep.(PolicyEnforcer)
		return ok
	case KindLogSink:
		_, ok := ep.(LogSink)
		return ok
	}
	return false
}

// DialectProviders returns every attached DialectProvider.
func (p *Points) DialectProviders() []DialectProvider {
	return cast[DialectProvider](p.list(KindDialectProvider))
}

// CatalogObjectProviders returns every attached CatalogObjectProvider.
func (p *Points) CatalogObjectProviders() []CatalogObjectProvider {
	return cast[CatalogObjectProvider](p.list(KindCatalogObjectProvider))
}

// ConnectionOpeners returns every attached ConnectionOpener.
func (p *Points) ConnectionOpeners() []ConnectionOpener {
	return cast[ConnectionOpener](p.list(KindConnectionOpener))
}

// GridRenderers returns every attached GridRenderer.
func (p *Points) GridRenderers() []GridRenderer { return cast[GridRenderer](p.list(KindGridRenderer)) }

// CellEditors returns every attached CellEditor.
func (p *Points) CellEditors() []CellEditor { return cast[CellEditor](p.list(KindCellEditor)) }

// ResultTransformers returns every attached ResultTransformer.
func (p *Points) ResultTransformers() []ResultTransformer {
	return cast[ResultTransformer](p.list(KindResultTransformer))
}

// Importers returns every attached Importer.
func (p *Points) Importers() []Importer { return cast[Importer](p.list(KindImporter)) }

// Exporters returns every attached Exporter.
func (p *Points) Exporters() []Exporter { return cast[Exporter](p.list(KindExporter)) }

// SQLActions returns every attached SQLAction.
func (p *Points) SQLActions() []SQLAction { return cast[SQLAction](p.list(KindSQLAction)) }

// EditorIntelligences returns every attached EditorIntelligence.
func (p *Points) EditorIntelligences() []EditorIntelligence {
	return cast[EditorIntelligence](p.list(KindEditorIntelligence))
}

// AIToolProviders returns every attached AIToolProvider.
func (p *Points) AIToolProviders() []AIToolProvider {
	return cast[AIToolProvider](p.list(KindAIToolProvider))
}

// UISkins returns every attached UISkin.
func (p *Points) UISkins() []UISkin { return cast[UISkin](p.list(KindUISkin)) }

// PolicyEnforcers returns every attached PolicyEnforcer.
func (p *Points) PolicyEnforcers() []PolicyEnforcer {
	return cast[PolicyEnforcer](p.list(KindPolicyEnforcer))
}

// LogSinks returns every attached LogSink.
func (p *Points) LogSinks() []LogSink { return cast[LogSink](p.list(KindLogSink)) }

func cast[T any](in []any) []T {
	out := make([]T, 0, len(in))
	for _, v := range in {
		out = append(out, v.(T))
	}
	return out
}
