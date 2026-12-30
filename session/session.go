// Package session is the product-agnostic connection/session surface of the
// L2 Host SDK. It mirrors workspace-spec/proto/session.proto and exposes only
// the DatabaseKind vocabulary plus capability downcasts; engine-specific
// behaviour stays behind dbcore's capability interfaces.
//
// Migration status: SKELETON. The concrete manager (open/close, per-database
// routing, transaction registry) is still owned by each product. This package
// carries the neutral shapes and the downcast adapters so products can compile
// against the SDK without importing a product's internal session type.
package session

import (
	"context"

	dscore "github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/host-sdk/internal/sdkerror"
)

// Kind is the SDK-facing engine vocabulary. It is intentionally an alias of
// the kernel's DatabaseKind so no product has to translate between two enums.
type Kind = dscore.DatabaseKind

// Re-export the kernel's engine names under SDK-facing names. Newer engines
// added to dbcore after v0.18.4 are available as dscore.Kind* directly; the
// SDK never hardcodes an engine vocabulary of its own.
const (
	KindSQLite   = dscore.KindSQLite
	KindPostgres = dscore.KindPostgres
	KindMySQL    = dscore.KindMySQL
	KindMSSQL    = dscore.KindMSSQL
	KindOracle   = dscore.KindOracle
	KindRedis    = dscore.KindRedis
	KindDM       = dscore.KindDM
)

// ConnectionSpec describes a saved connection. DSN is opaque to the SDK, just
// as it is in the L0 contract; only the kernel parses it.
type ConnectionSpec struct {
	ID          string            `json:"id"`
	Kind        Kind              `json:"kind"`
	DSN         string            `json:"dsn"`
	DisplayName string            `json:"displayName"`
	Options     map[string]string `json:"options,omitempty"`
}

// ExecutionOrigin mirrors the L0 enum workspace-spec/proto/session.proto
// (ExecutionOrigin): WHO initiated a statement. The wire literals ("user",
// "app") are pinned by workspace-spec/conformance/execution-origin.json.
// host-sdk pins a released spec module, so the shape is mirrored here as plain
// strings — the same pattern as Kind's kernel alias — and must stay
// byte-identical with the L0 schema enum in
// workspace-spec/schema/session.schema.json.
type ExecutionOrigin string

const (
	// OriginUnspecified is the zero value: unattributed execution; it must
	// never be logged as OriginUser or OriginApp.
	OriginUnspecified ExecutionOrigin = ""
	// OriginUser is an interactive human-initiated statement.
	OriginUser ExecutionOrigin = "user"
	// OriginApp is product/agent-generated work (metadata, automation, MCP).
	OriginApp ExecutionOrigin = "app"
)

// Handle identifies one live session on one database/schema.
type Handle struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connectionId"`
	Database     string `json:"database"`
	Schema       string `json:"schema"`
	// Execution provenance of statements run on this session (P4, mirrors L0
	// SessionHandle origin/purpose/log_query). Zero values reproduce the
	// pre-P4 shape: origin unset, purpose empty, history logging off.
	Origin   ExecutionOrigin `json:"origin,omitempty"`
	Purpose  string          `json:"purpose,omitempty"`
	LogQuery bool            `json:"logQuery,omitempty"`
}

// Manager is the surface every product host consumes. A rendering shell may
// keep its own instance registry behind this interface; the SDK never reaches
// into a product's connection struct.
type Manager interface {
	Open(ctx context.Context, spec ConnectionSpec, database, schema string) (Handle, error)
	Close(ctx context.Context, sessionID string) error
	// Connection returns the kernel connection that owns the session. SQL and
	// KV capabilities are probed through it; unsupported engines return
	// dscore.ErrNotSupported, never a product-local error.
	Connection(ctx context.Context, sessionID string) (dscore.Connection, error)
}

// SQLSession narrows a session to a relational engine and hands back the
// kernel's SQLDriver capability. Product code that only needs SQL depends on
// this, not on a concrete driver type.
type SQLSession interface {
	SQL(ctx context.Context, sessionID string) (dscore.SQLDriver, error)
}

// TxSession narrows a session to a transaction-capable engine.
type TxSession interface {
	Tx(ctx context.Context, sessionID string) (dscore.SQLTxDriver, error)
}

// NotYetImplemented is the shared sentinel for manager methods whose concrete
// implementation has not been lifted yet. Products implementing Manager
// themselves should return their own errors; this is for the SDK's placeholders.
var NotYetImplemented = sdkerror.ErrNotImplemented

// SQLFrom adapts a kernel connection to the SQL capability. It is the thin
// delegation skeleton products call from their SQLSession.SQL implementation.
func SQLFrom(c dscore.Connection) (dscore.SQLDriver, error) {
	return c.AsSQL()
}

// TxFrom adapts a kernel connection to the transaction capability.
func TxFrom(c dscore.Connection) (dscore.SQLTxDriver, error) {
	return c.AsSQLTx()
}
