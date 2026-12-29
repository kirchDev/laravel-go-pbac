package pbac_test

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/kirchDev/laravel-go-pbac"
)

// Library and Document embed model.Model, as the models of a new
// application do. It records the connection and the loaded relationships in
// the struct itself.
type Library struct {
	model.Model

	ID        int64
	Name      string
	Documents []Document `model:"has_many"`
}

type Document struct {
	model.Model

	ID        int64
	LibraryID int64
	Library   *Library `model:"belongs_to"`
}

func (d Document) PBACContexts() []any { return []any{d.Library} }

func (d *Document) Deleting(ctx context.Context) error { return pbac.CleanupModel(ctx, d) }

func trackedModels(t testing.TB) context.Context {
	t.Helper()

	return newApp(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, db.Migration{
			Name: "2026_01_01_000001_create_documents",
			Run: func(ctx context.Context) error {
				if err := schema.Create(ctx, "libraries", func(table *schema.Blueprint) {
					table.ID()
					table.String("name")
				}); err != nil {
					return err
				}

				return schema.Create(ctx, "documents", func(table *schema.Blueprint) {
					table.ID()
					table.ForeignID("library_id")
				})
			},
		})
	})).Context()
}

func TestLoadedRelationshipsDoNotChangeAContext(t *testing.T) {
	t.Parallel()
	ctx := trackedModels(t)
	library := Library{Name: "Docs"}
	check(t, model.Create(ctx, &library))

	plain := must(model.Find[Library](ctx, library.ID))
	loaded := must(model.Query[Library]().With("documents").Find(ctx, library.ID))
	if !loaded.RelationLoaded("documents") || plain.RelationLoaded("documents") {
		t.Fatal("the copies must differ in what they have loaded")
	}
	if got := pbac.Contexts(within(t, ctx, &library, &plain, &loaded)); len(got) != 1 || got[0].Type != "library" {
		t.Fatalf("got contexts %v, want the library once", got)
	}

	plain.Name = "Renamed"
	if _, err := pbac.WithContexts(ctx, &plain, &loaded); err == nil {
		t.Fatal("copies that store different attributes must be refused")
	}
}

func TestTrackedModelsAuthorizeAndCleanUp(t *testing.T) {
	t.Parallel()
	ctx := trackedModels(t)
	library := Library{Name: "Docs"}
	check(t, model.Create(ctx, &library))
	document := Document{LibraryID: library.ID}
	check(t, model.Create(ctx, &document))
	document = must(model.Query[Document]().With("library").Find(ctx, document.ID))

	user := &User{ID: 1}
	editor := must(pbac.FindOrCreateRoleIn(ctx, pbac.In(&library), "editor"))
	check(t, editor.GivePermissionTo(ctx, "documents.update", pbac.TargetOf(&document)))
	hold(t, ctx, user, editor)

	in := within(t, ctx, &library)
	if !allows(t, in, user, "documents.update", pbac.TargetOf(&document)) {
		t.Fatal("a role of the loaded library must reach its document")
	}

	check(t, model.Delete(ctx, &document))
	if must(editor.HasPermissionTo(ctx, "documents.update", pbac.TargetOf(&document))) {
		t.Fatal("deleting the document must remove the grant for it")
	}
}
