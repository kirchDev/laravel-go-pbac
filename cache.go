package pbac

import (
	"context"
	"database/sql"
	"sync"

	laravel "go.laravel.com"
	"go.laravel.com/db"
)

type lookupKey struct {
	connection *sql.DB
	name       string
}

// store is what one unit of work has already looked up: one HTTP request, job
// attempt, command or scheduled task. A miss is kept as well: an ability with
// no permission row is asked about on every check, and each would otherwise
// query again.
type store struct {
	mu          sync.Mutex
	permissions map[lookupKey]*Permission
	decisions   map[lookupKey]*Decision
	policies    map[*sql.DB]*policyLoad
	textUUIDs   map[*sql.DB]bool
	last        *Decision
	revision    uint64
}

// unitStore returns the store of ctx's unit of work. Laravel for Go drops it when
// the unit of work ends, so nothing outlives its request.
var unitStore = laravel.Once(func(context.Context) (*store, error) {
	return &store{
		permissions: map[lookupKey]*Permission{},
		decisions:   map[lookupKey]*Decision{},
		policies:    map[*sql.DB]*policyLoad{},
		textUUIDs:   map[*sql.DB]bool{},
	}, nil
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
	s.clear()
	if db.InTransaction(ctx) {
		// An outside check can refill the cache before this write commits.
		_ = db.AfterCommit(ctx, func(context.Context) error {
			s.clear()

			return nil
		})
	}
}

func (s *store) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.permissions)
	clear(s.decisions)
	clear(s.policies)
	s.revision++
}

func (s *store) permission(name lookupKey) (*Permission, bool, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	permission, ok := s.permissions[name]

	return permission, ok, s.revision
}

func (s *store) rememberPermission(name lookupKey, permission *Permission, revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision == s.revision {
		s.permissions[name] = permission
	}
}

func (s *store) decision(key lookupKey) (*Decision, bool, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	decision, ok := s.decisions[key]

	return decision, ok, s.revision
}

func (s *store) rememberDecision(key lookupKey, decision *Decision, revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision == s.revision {
		s.decisions[key] = decision
	}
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
