package pbac

import (
	"fmt"
	"net/http"
)

// InvalidContextError is a context that can't be used: something that is
// neither a model nor a *Target, a model without a key, or two copies of one
// context that differ in what they store.
type InvalidContextError struct {
	Reason string
}

func (e *InvalidContextError) Error() string { return "pbac: " + e.Reason }

// StatusCode is 500: the calling code passed the context.
func (*InvalidContextError) StatusCode() int { return http.StatusInternalServerError }

// PlaceRequiredError is a call that works in one place — assigning, removing,
// syncing or finding roles — made without naming the place while it can't be
// taken from the active contexts: there is none, or more than one. The call
// never falls back to the global roles, so a forgotten context can't silently
// change them.
type PlaceRequiredError struct {
	// Active is the number of active contexts.
	Active int
}

func (e *PlaceRequiredError) Error() string {
	if e.Active == 0 {
		return "pbac: no active context to take the role's place from; name it with pbac.Global() or pbac.In(context)"
	}

	return fmt.Sprintf("pbac: %d active contexts, so the role's place is ambiguous; name it with pbac.Global() or pbac.In(context)", e.Active)
}

// StatusCode is 500: the calling code has to name the place.
func (*PlaceRequiredError) StatusCode() int { return http.StatusInternalServerError }

// RoleNotFoundError is a role that doesn't exist in the place it was looked
// up in.
type RoleNotFoundError struct {
	// Name is the role's name, or its key for a lookup by key.
	Name string
	// Scope is the place: global, or the context as type:key.
	Scope string
}

func (e *RoleNotFoundError) Error() string {
	return fmt.Sprintf("Role [%s] not found (%s).", e.Name, e.Scope)
}

// StatusCode is 404.
func (*RoleNotFoundError) StatusCode() int { return http.StatusNotFound }

// PermissionNotFoundError is a permission that doesn't exist.
type PermissionNotFoundError struct {
	Name string
}

func (e *PermissionNotFoundError) Error() string {
	return fmt.Sprintf("Permission [%s] not found.", e.Name)
}

// StatusCode is 404.
func (*PermissionNotFoundError) StatusCode() int { return http.StatusNotFound }

// InvalidPolicyEntryError reports invalid settings or an invalid ID for an
// access policy entry.
type InvalidPolicyEntryError struct {
	Reason string
}

func (e *InvalidPolicyEntryError) Error() string { return e.Reason }

// StatusCode is 422.
func (*InvalidPolicyEntryError) StatusCode() int { return http.StatusUnprocessableEntity }

// PolicyEntryNotFoundError reports that no access policy entry has the ID.
type PolicyEntryNotFoundError struct {
	ID Key
}

func (e *PolicyEntryNotFoundError) Error() string {
	return fmt.Sprintf("Unknown policy entry [%s].", e.ID)
}

// StatusCode is 404.
func (*PolicyEntryNotFoundError) StatusCode() int { return http.StatusNotFound }

// UnknownConditionError is a grant that names a condition the application
// did not register.
type UnknownConditionError struct {
	Name string
}

func (e *UnknownConditionError) Error() string {
	return fmt.Sprintf("pbac: permission condition %q is not registered", e.Name)
}

// StatusCode is 422.
func (*UnknownConditionError) StatusCode() int { return http.StatusUnprocessableEntity }

// GrantConditionConflictError reports that a role already grants a permission
// for the same target with a different condition.
type GrantConditionConflictError struct {
	Role       string
	Permission string
}

func (e *GrantConditionConflictError) Error() string {
	return fmt.Sprintf("pbac: role %s already grants permission %s with a different condition; revoke the grant before changing it", e.Role, e.Permission)
}

// StatusCode is 409.
func (*GrantConditionConflictError) StatusCode() int { return http.StatusConflict }

// InvalidScopeError is a console command whose flags don't name exactly one
// place.
type InvalidScopeError struct {
	Reason string
}

func (e *InvalidScopeError) Error() string { return e.Reason }

// StatusCode is 422.
func (*InvalidScopeError) StatusCode() int { return http.StatusUnprocessableEntity }

// InvalidRoleLimitError is an empty limit or a limit on a global role.
type InvalidRoleLimitError struct {
	Reason string
}

func (e *InvalidRoleLimitError) Error() string { return "pbac: " + e.Reason }

// StatusCode is 422.
func (*InvalidRoleLimitError) StatusCode() int { return http.StatusUnprocessableEntity }

// ConfigError is a setting in [Config] that can't be used. [PBAC.Register]
// returns it, so the application refuses to start.
type ConfigError struct {
	Setting string
	Reason  string
}

func (e *ConfigError) Error() string {
	return fmt.Sprintf("pbac.Config.%s is invalid: %s", e.Setting, e.Reason)
}

// StatusCode is 500.
func (*ConfigError) StatusCode() int { return http.StatusInternalServerError }
