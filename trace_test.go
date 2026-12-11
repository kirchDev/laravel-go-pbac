package pbac_test

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"go.laravel.com/laraveltest"

	"github.com/kirchDev/laravel-go-pbac"
)

var production = laraveltest.Env(map[string]string{"APP_ENV": "production", "APP_DEBUG": "false"})

// allowedDecision returns user 1's decision on posts.update, which its role
// grants.
func allowedDecision(t *testing.T, ctx context.Context) *pbac.Decision {
	t.Helper()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))

	return must(pbac.Inspect(ctx, user, "posts.update"))
}

const unredacted = "role_permission_grant(role_id=1, role=editor, context_type=, context_id=, holder_type=user, holder_id=1) → role_permission_query(allowed=true, targeted=false) → role_permission_allowed"

func TestTracesAreRedactedInProduction(t *testing.T) {
	t.Parallel()
	decision := allowedDecision(t, newApp(t, production).Context())
	trace := decision.Trace()

	if !trace.IsRedacted() {
		t.Fatal("production without APP_DEBUG redacts")
	}
	if got := trace.Formatted(); got != "role_permission_grant → role_permission_query → role_permission_allowed" {
		t.Fatalf("got %q, want the step names only", got)
	}
	for _, entry := range trace.Visible() {
		if len(entry.Context) != 0 {
			t.Fatalf("got %v, want no context", entry)
		}
	}
	if all := trace.All(); len(all[0].Context) != 6 || len(all[1].Context) != 2 {
		t.Fatalf("All keeps the context, got %v", all)
	}
	want := []pbac.TraceEntry{{Step: "role_permission_grant"}, {Step: "role_permission_query"}, {Step: "role_permission_allowed"}}
	if got := trace.Redacted(); !slices.EqualFunc(got, want, func(a, b pbac.TraceEntry) bool { return a.Step == b.Step && len(a.Context) == 0 }) {
		t.Fatalf("got %v", got)
	}
}

func TestDebugModeKeepsTheTrace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, laraveltest.Env(map[string]string{"APP_ENV": "production", "APP_DEBUG": "true"})).Context()

	if got := allowedDecision(t, ctx).Trace().Formatted(); got != unredacted {
		t.Fatalf("got %q", got)
	}
}

func TestTheRedactionCanBeForced(t *testing.T) {
	t.Parallel()
	forcedOff := newApp(t, production, laraveltest.Env(map[string]string{"PBAC_TRACE_REDACT": "false"})).Context()
	if got := allowedDecision(t, forcedOff).Trace().Formatted(); got != unredacted {
		t.Fatalf("PBAC_TRACE_REDACT=false: got %q", got)
	}

	forcedOn := newApp(t, laraveltest.Env(map[string]string{"APP_ENV": "local", "PBAC_TRACE_REDACT": "true"})).Context()
	if !allowedDecision(t, forcedOn).Trace().IsRedacted() {
		t.Fatal("PBAC_TRACE_REDACT=true redacts outside production")
	}

	redact := true
	inCode := newApp(t, withConfig(func(cfg *pbac.Config) { cfg.RedactTraces = &redact })).Context()
	if !pbac.TraceRedacted(inCode) {
		t.Fatal("Config.RedactTraces forces it in code")
	}
}

func TestWithUnredactedTraceShowsTheFullTrace(t *testing.T) {
	t.Parallel()
	ctx := newApp(t, production).Context()
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))

	redacted := must(pbac.Inspect(ctx, user, "posts.update"))
	debug := pbac.WithUnredactedTrace(ctx)
	full := must(pbac.Inspect(debug, user, "posts.update"))

	if got := full.Trace().Formatted(); got != unredacted {
		t.Fatalf("got %q, want the cached decision unredacted inside the scope", got)
	}
	if got := pbac.LastDecision(debug).Trace().Formatted(); got != unredacted {
		t.Fatalf("LastDecision: got %q", got)
	}
	if !redacted.Trace().IsRedacted() || !pbac.TraceRedacted(ctx) {
		t.Fatal("the scope ends with its context")
	}
}

// records captures what the default logger receives.
type records struct {
	mu   sync.Mutex
	list []slog.Record
}

func (r *records) Enabled(context.Context, slog.Level) bool { return true }
func (r *records) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *records) WithGroup(string) slog.Handler            { return r }

func (r *records) Handle(_ context.Context, record slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if record.Message == "pbac.decision" {
		r.list = append(r.list, record)
	}

	return nil
}

func (r *records) attrs() []map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]map[string]string, len(r.list))
	for i, record := range r.list {
		all[i] = map[string]string{"level": record.Level.String()}
		record.Attrs(func(attr slog.Attr) bool {
			all[i][attr.Key] = attr.Value.String()

			return true
		})
	}

	return all
}

// capture sends the default logger to a recorder for the rest of the test.
// Tests that use it don't run in parallel, because the default logger is
// shared by the whole process.
func capture(t *testing.T) *records {
	t.Helper()
	recorder := &records{}
	previous := slog.Default()
	slog.SetDefault(slog.New(recorder))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return recorder
}

func TestDenialsAreLoggedWhenAskedFor(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"PBAC_TRACE_LOG": "true"}))
	ctx := within(t, client.Context(), &Team{ID: 4})
	recorder := capture(t)
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))
	must(pbac.FindOrCreatePermission(ctx, "posts.delete"))

	must(pbac.Inspect(ctx, user, "posts.update"))
	must(pbac.Inspect(ctx, user, "posts.delete"))
	must(pbac.Inspect(ctx, user, "posts.delete"))
	must(pbac.Inspect(ctx, user, "unmanaged"))

	logged := recorder.attrs()
	if len(logged) != 1 {
		t.Fatalf("got %v, want the fresh denial only", logged)
	}
	want := map[string]string{
		"level":    "INFO",
		"allowed":  "false",
		"reason":   pbac.ReasonNoMatchingRolePermission,
		"ability":  "posts.delete",
		"actor":    "user:1",
		"contexts": "[team:4]",
		"trace":    "role_permission_query(allowed=false, targeted=false) → no_matching_role_permission",
	}
	for key, value := range want {
		if logged[0][key] != value {
			t.Errorf("%s: got %q, want %q", key, logged[0][key], value)
		}
	}
}

func TestEveryDecisionIsLoggedOnAll(t *testing.T) {
	ctx := newApp(t, laraveltest.Env(map[string]string{
		"PBAC_TRACE_LOG": "true", "PBAC_TRACE_LOG_ON": "all", "PBAC_TRACE_LOG_LEVEL": "warn",
	})).Context()
	recorder := capture(t)
	user := &User{ID: 1}
	check(t, pbac.AssignRoleIn(ctx, pbac.Global(), user, role(t, ctx, "editor", "posts.update")))

	must(pbac.Inspect(ctx, user, "posts.update"))

	logged := recorder.attrs()
	if len(logged) != 1 || logged[0]["allowed"] != "true" || logged[0]["level"] != "WARN" {
		t.Fatalf("got %v, want the allowed decision at WARN", logged)
	}
}

func TestNothingIsLoggedByDefault(t *testing.T) {
	ctx := newApp(t).Context()
	recorder := capture(t)
	must(pbac.FindOrCreatePermission(ctx, "posts.delete"))

	must(pbac.Inspect(ctx, &User{ID: 1}, "posts.delete"))

	if logged := recorder.attrs(); len(logged) != 0 {
		t.Fatalf("got %v, want nothing logged", logged)
	}
}
