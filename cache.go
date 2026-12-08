package pbac

import (
	"context"
	"sync"

	laravel "go.laravel.com"
)

// store is what one unit of work has already looked up: one HTTP request, job
// attempt, command or scheduled task. A miss is kept as well: an ability with
// no permission row is asked about on every check, and each would otherwise
// query again.
type store struct {
	mu          sync.Mutex
	permissions map[string]*Permission
	decisions   map[string]*Decision
	last        *Decision
}

// unitStore returns the store of ctx's unit of work. Laravel for Go drops it when
// the unit of work ends, so nothing outlives its request.
var unitStore = laravel.Once(func(context.Context) (*store, error) {
	return &store{permissions: map[string]*Permission{}, decisions: map[string]*Decision{}}, nil
})

func storeOf(ctx context.Context) *store {
	s, _ := unitStore(ctx)

	return s
}

// ForgetCached forgets the decisions and permissions the current unit of work
// has looked up. Every write through the package calls it, so a check after a
// write never sees the state before it. Call it after writing to the PBAC
// tables some other way.
func ForgetCached(ctx context.Context) {
	s := storeOf(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.permissions)
	clear(s.decisions)
}

func (s *store) permission(name string) (*Permission, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	permission, ok := s.permissions[name]

	return permission, ok
}

func (s *store) rememberPermission(name string, permission *Permission) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permissions[name] = permission
}

func (s *store) decision(key string) (*Decision, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	decision, ok := s.decisions[key]

	return decision, ok
}

func (s *store) rememberDecision(key string, decision *Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decisions[key] = decision
}

func (s *store) remember(decision *Decision) {
	if decision == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = decision
}

// LastDecision returns the decision of the latest check in ctx's unit of work
// that PBAC decided, such as the one behind an [Ability] that
// auth.Authorize ran, or nil when there was none.
func LastDecision(ctx context.Context) *Decision {
	s := storeOf(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.last
}
