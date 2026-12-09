package migrations

import (
	"context"
	"testing"
)

// StubServerVersion makes the migrations read version as the database
// server's until the test ends. A test that calls it doesn't run in parallel.
func StubServerVersion(t *testing.T, version ...int) {
	t.Helper()
	original := serverVersion
	serverVersion = func(context.Context) ([]int, error) { return version, nil }
	t.Cleanup(func() { serverVersion = original })
}
