package pbac

import (
	"fmt"
	"strings"

	"go.laravel.com/auth"
)

// The reason codes a [Decision] carries.
const (
	ReasonRolePermissionAllowed    = "pbac.role_permission_allowed"
	ReasonNoMatchingRolePermission = "pbac.no_matching_role_permission"
	ReasonPermissionNotFound       = "pbac.permission_not_found"
	ReasonPolicyAllowed            = "pbac.policy_allowed"
	ReasonPolicyDenied             = "pbac.policy_denied"
	ReasonActorNotModel            = "pbac.actor_not_model"
	ReasonActorResolutionFailed    = "pbac.actor_resolution_failed"
	ReasonContextResolutionFailed  = "pbac.context_resolution_failed"
	ReasonConnectionMismatch       = "pbac.connection_mismatch"
)

// Decision is the outcome of a PBAC check, with the reason and the steps that
// led to it.
type Decision struct {
	allowed bool
	reason  string
	trace   Trace
}

// Allowed reports whether the check allowed the ability.
func (d *Decision) Allowed() bool { return d.allowed }

// Denied reports whether the check denied the ability.
func (d *Decision) Denied() bool { return !d.allowed }

// Reason returns a stable reason code, such as pbac.role_permission_allowed.
func (d *Decision) Reason() string { return d.reason }

// Trace returns the steps behind the decision.
func (d *Decision) Trace() Trace { return d.trace }

// Err returns nil for an allowed decision, and otherwise an auth denial whose
// message is the reason code, ready for a policy's ability to return.
func (d *Decision) Err() error {
	if d.allowed {
		return nil
	}

	return auth.Deny(d.reason)
}

// withRedaction returns d with its trace redacted or not, sharing the entries.
func (d *Decision) withRedaction(redacted bool) *Decision {
	if d.trace.redacted == redacted {
		return d
	}
	copied := *d
	copied.trace.redacted = redacted

	return &copied
}

// Field is one value of a [TraceEntry]'s context.
type Field struct {
	Key   string
	Value any
}

// TraceEntry is one step of a [Trace].
type TraceEntry struct {
	Step    string
	Context []Field
}

// Trace is the steps a check went through, in order.
type Trace struct {
	entries  []TraceEntry
	redacted bool
}

func (t *Trace) add(step string, context ...Field) {
	t.entries = append(t.entries, TraceEntry{Step: step, Context: context})
}

// All returns every entry with its context, whatever the redaction policy.
func (t Trace) All() []TraceEntry {
	return append([]TraceEntry(nil), t.entries...)
}

// Redacted returns the entries without their context; the step names stay.
func (t Trace) Redacted() []TraceEntry {
	entries := make([]TraceEntry, len(t.entries))
	for i, entry := range t.entries {
		entries[i] = TraceEntry{Step: entry.Step}
	}

	return entries
}

// IsRedacted reports whether [Trace.Visible] drops the context.
func (t Trace) IsRedacted() bool { return t.redacted }

// Visible returns the entries honouring the redaction policy: in production,
// only the step names.
func (t Trace) Visible() []TraceEntry {
	if t.redacted {
		return t.Redacted()
	}

	return t.All()
}

// Formatted returns a compact form for logs, honouring the redaction policy,
// such as role_permission_query(allowed=true, targeted=false) →
// role_permission_allowed.
func (t Trace) Formatted() string {
	parts := make([]string, 0, len(t.entries))
	for _, entry := range t.Visible() {
		if len(entry.Context) == 0 {
			parts = append(parts, entry.Step)

			continue
		}
		fields := make([]string, len(entry.Context))
		for i, field := range entry.Context {
			fields[i] = fmt.Sprintf("%s=%v", field.Key, field.Value)
		}
		parts = append(parts, entry.Step+"("+strings.Join(fields, ", ")+")")
	}

	return strings.Join(parts, " → ")
}
