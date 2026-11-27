package hooks

import (
	"context"
	"time"

	"podux/internal/application/integration"

	"github.com/pocketbase/pocketbase/core"
)

// registerIntegrationHooks handles fh_integrations events.
func registerIntegrationHooks(app core.App) {
	// Auto-validate integration credentials after creation.
	// Runs in a goroutine so the create response is not blocked.
	app.OnRecordAfterCreateSuccess("fh_integrations").BindFunc(func(e *core.RecordEvent) error {
		id := e.Record.Id
		intType := e.Record.GetString("integrationsType")
		credentials := e.Record.GetString("credentials")

		go func(id, intType, credentials string) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			logger := app.Logger().With(
				"integrationId", id,
				"integrationType", intType,
				"source", "auto-validate",
			)

			record, err := app.FindRecordById("fh_integrations", id)
			if err != nil {
				logger.Error("auto-validate: record not found", "error", err)
				return
			}

			status := ""
			var accounts []integration.CloudflareAccount
			switch intType {
			case "cloudflare":
				validated, validateErr := integration.ValidateCloudflare(ctx, credentials, logger)
				if validateErr != nil {
					status = "invalid"
					logger.Warn("auto-validate: cloudflare validation failed", "error", validateErr)
				} else {
					status = "active"
					accounts = validated
					logger.Info("auto-validate: cloudflare validation passed", "accountCount", len(accounts))
				}
			default:
				logger.Debug("auto-validate: skipping unsupported type", "type", intType)
				return
			}

			// Re-fetch before saving: validation takes seconds, and a stale
			// record would overwrite metadata written in the meantime (DNS
			// entries, tunnel info).
			record, err = app.FindRecordById("fh_integrations", id)
			if err != nil {
				logger.Error("auto-validate: record disappeared before save", "error", err)
				return
			}
			// A delete may have started while validation was running. Never
			// overwrite a teardown status: the record is about to disappear and
			// the cleanup state machine must stay in control.
			if status := record.GetString("status"); status == integration.StatusDeleting || status == integration.StatusCleanupFailed {
				logger.Info("auto-validate: skipping save, integration is being deleted", "status", status)
				return
			}
			record.Set("status", status)
			if accounts != nil {
				record.Set("metadata", integration.WithAccounts(record.Get("metadata"), accounts))
			}

			if saveErr := app.Save(record); saveErr != nil {
				logger.Error("auto-validate: failed to save record", "error", saveErr)
			}
		}(id, intType, credentials)

		return e.Next()
	})
}
