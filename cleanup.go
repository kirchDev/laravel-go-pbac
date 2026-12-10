package pbac

import (
	"context"

	"go.laravel.com/db"
)

// CleanupModel removes the model's assignments and lock and the roles and
// policy entries it owns as a context. Pass a model pointer or a [*Target]
// with its morph type and key. Invalid identities return [*InvalidContextError].
//
// Call CleanupModel from the model's Deleting hook for a permanent delete.
// For deletes outside the hook, call it in the same [db.Transaction] as the
// delete and return any error from the transaction callback. The application
// keeps new access data from being written for the retired key and can call
// CleanupModel again before that key is reused.
func CleanupModel[T any](ctx context.Context, m *T) error {
	actor, _, err := contextOf(m)
	if err != nil {
		return err
	}
	p := From(ctx)
	defer ForgetCached(ctx)

	return db.Transaction(ctx, func(ctx context.Context) error {
		if err := p.lockHolder(ctx, actor); err != nil {
			return err
		}
		if _, err := p.assignment(actor).Delete(ctx); err != nil {
			return err
		}
		// Foreign keys remove role grants, dependent assignments and policy links.
		place := Place{context: actor}
		for _, table := range []string{p.config.Tables.Roles, p.config.Tables.Policies} {
			if _, err := inPlace(db.Table(table), place, "").Delete(ctx); err != nil {
				return err
			}
		}

		_, err := db.Table(p.config.Tables.AssignmentLocks).
			WhereEq("holder", holderLockKey(actor)).Delete(ctx)

		return err
	})
}
