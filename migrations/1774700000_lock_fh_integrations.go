package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// init locks the fh_integrations collection to superusers only. The record
// stores a plaintext Cloudflare API token and the tunnel token, so PocketBase's
// built-in collection API must not expose it to any authenticated user. The
// application serves the same data through /api/integrations, which masks
// credentials and strips the tunnel token.
func init() {
	m.Register(func(app core.App) error {
		collection, err := app.FindCollectionByNameOrId("pbc_1339991802")
		if err != nil {
			return err
		}

		collection.ListRule = nil
		collection.ViewRule = nil
		collection.CreateRule = nil
		collection.UpdateRule = nil
		collection.DeleteRule = nil

		return app.Save(collection)
	}, func(app core.App) error {
		collection, err := app.FindCollectionByNameOrId("pbc_1339991802")
		if err != nil {
			return err
		}

		rule := "@request.auth.id != ''"
		collection.ListRule = &rule
		collection.ViewRule = &rule
		collection.CreateRule = &rule
		collection.UpdateRule = &rule
		collection.DeleteRule = &rule

		return app.Save(collection)
	})
}
