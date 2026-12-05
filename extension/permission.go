package extension

import (
	"errors"
	"sync"
	"time"
)

// ErrNotPermitted is returned when a component asks for a permission it did
// not declare (or that the host policy withholds). Deny by default: an
// undeclared permission is never granted.
var ErrNotPermitted = errors.New("extension: permission not granted")

// AuditEntry records one permission decision. It carries the capability name
// only — never arguments, SQL or user content (PROTOCOL-v3 §7).
type AuditEntry struct {
	Component  string
	Permission string
	Allowed    bool
	At         time.Time
}

// Broker answers "may component X use permission P" from what X declared at
// install time. It never grants anything that was not declared.
type Broker struct {
	mu       sync.Mutex
	declared map[string]map[string]struct{}
	// policy is an optional host restriction applied on top of the declaration
	// (e.g. a user setting that withholds ui:clipboard).
	policy func(component, permission string) bool
	// audit receives every denied request, and every granted one when
	// auditAllowed is set.
	audit        func(AuditEntry)
	auditAllowed bool
	now          func() time.Time
}

// BrokerOptions configures a Broker. Every field is optional.
type BrokerOptions struct {
	Policy       func(component, permission string) bool
	Audit        func(AuditEntry)
	AuditAllowed bool
	Now          func() time.Time
}

// NewBroker returns an empty, deny-by-default broker.
func NewBroker(opts BrokerOptions) *Broker {
	b := &Broker{
		declared:     make(map[string]map[string]struct{}),
		policy:       opts.Policy,
		audit:        opts.Audit,
		auditAllowed: opts.AuditAllowed,
		now:          opts.Now,
	}
	if b.now == nil {
		b.now = time.Now
	}
	return b
}

// Declare records the permission set a component declared. It replaces any
// earlier declaration. Empty strings are ignored.
func (b *Broker) Declare(component string, permissions []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	set := make(map[string]struct{}, len(permissions))
	for _, p := range permissions {
		if p != "" {
			set[p] = struct{}{}
		}
	}
	b.declared[component] = set
}

// Revoke forgets a component's declaration, so every later request is denied.
func (b *Broker) Revoke(component string) {
	b.mu.Lock()
	delete(b.declared, component)
	b.mu.Unlock()
}

// Declared returns the permissions currently declared by component, in no
// particular order.
func (b *Broker) Declared(component string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.declared[component]))
	for p := range b.declared[component] {
		out = append(out, p)
	}
	return out
}

// Require returns nil when component declared permission and the host policy
// does not withhold it; otherwise ErrNotPermitted. Every denial goes to the
// audit callback.
func (b *Broker) Require(component, permission string) error {
	b.mu.Lock()
	_, declared := b.declared[component][permission]
	allowed := declared && (b.policy == nil || b.policy(component, permission))
	notify, at := b.audit, b.now()
	b.mu.Unlock()

	if notify != nil && (!allowed || b.auditAllowed) {
		notify(AuditEntry{Component: component, Permission: permission, Allowed: allowed, At: at})
	}
	if !allowed {
		return ErrNotPermitted
	}
	return nil
}
