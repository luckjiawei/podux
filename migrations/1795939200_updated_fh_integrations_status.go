package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// init adds the teardown statuses to fh_integrations.status. "deleting" marks a
// record whose cloudflared process is stopped and whose tunnel is being removed
// in the background; "cleanup_failed" means that cleanup gave up and the user
// can retry it. The record keeps its credentials until the cleanup succeeds, so
// these values must be selectable.
func init() {
	m.Register(func(app core.App) error {
		collection, err := app.FindCollectionByNameOrId("pbc_1339991802")
		if err != nil {
			return err
		}

		field, ok := collection.Fields.GetByName("status").(*core.SelectField)
		if !ok {
			return nil
		}
		for _, value := range []string{"deleting", "cleanup_failed"} {
			if !containsValue(field.Values, value) {
				field.Values = append(field.Values, value)
			}
		}

		return app.Save(collection)
	}, func(app core.App) error {
		collection, err := app.FindCollectionByNameOrId("pbc_1339991802")
		if err != nil {
			return err
		}

		// Reset records that use a teardown status before removing the values,
		// otherwise their next save fails validation.
		if _, err := app.DB().NewQuery(
			`UPDATE fh_integrations SET status = 'invalid' WHERE status IN ('deleting', 'cleanup_failed')`,
		).Execute(); err != nil {
			return err
		}

		field, ok := collection.Fields.GetByName("status").(*core.SelectField)
		if !ok {
			return nil
		}
		values := make([]string, 0, len(field.Values))
		for _, value := range field.Values {
			if value == "deleting" || value == "cleanup_failed" {
				continue
			}
			values = append(values, value)
		}
		field.Values = values

		return app.Save(collection)
	})
}

func containsValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
