package pbac

import (
	"fmt"
	"net/http"
)

// NoActiveOrganisationError is a role looked up by name while organisations
// are enabled, outside [WithOrganisation]. The lookup never falls back to a
// global role of the same name, so this is a bug in the calling code.
type NoActiveOrganisationError struct {
	Name string
}

func (e *NoActiveOrganisationError) Error() string {
	return fmt.Sprintf(
		"Refusing to resolve role [%s]: no active organisation. Use pbac.Global for a global role, or run the call inside pbac.WithOrganisation.",
		e.Name,
	)
}

// StatusCode is 500: the calling code forgot to scope the lookup.
func (*NoActiveOrganisationError) StatusCode() int { return http.StatusInternalServerError }

// RoleNotFoundError is a role that doesn't exist in the scope it was looked up
// in.
type RoleNotFoundError struct {
	// Name is the role's name, or its key for a lookup by key.
	Name string
	// Scope is global, the organisation's key, or empty while organisations
	// are disabled.
	Scope string
}

func (e *RoleNotFoundError) Error() string {
	if e.Scope == "" {
		return fmt.Sprintf("Role [%s] not found.", e.Name)
	}

	return fmt.Sprintf("Role [%s] not found (organisation: %s).", e.Name, e.Scope)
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

// InvalidScopeError is a console command's scope flag that the organisation
// setting rules out, or a missing one.
type InvalidScopeError struct {
	Reason string
}

func (e *InvalidScopeError) Error() string { return e.Reason }

// StatusCode is 422.
func (*InvalidScopeError) StatusCode() int { return http.StatusUnprocessableEntity }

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
