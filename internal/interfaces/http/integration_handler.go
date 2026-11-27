package httphandler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"podux/internal/application/integration"
	"podux/internal/application/tunnel"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// integrationCleanupTimeout bounds the post-response tunnel cleanup. The tunnel
// delete retries for about three minutes, so allow a little slack.
var integrationCleanupTimeout = 4 * time.Minute

// IntegrationHandler exposes integration-related API routes.
type IntegrationHandler struct {
	app            core.App
	tunnelProvider tunnel.Provider
	cloudflare     *integration.CloudflareService
	// deleteTunnel removes the Cloudflare tunnel of an integration. It is a
	// field so tests can drive the cleanup state machine without the API.
	deleteTunnel func(ctx context.Context, integrationID string) error
}

func NewIntegrationHandler(
	app core.App,
	tunnelProvider tunnel.Provider,
	cloudflare *integration.CloudflareService,
) *IntegrationHandler {
	handler := &IntegrationHandler{
		app:            app,
		tunnelProvider: tunnelProvider,
		cloudflare:     cloudflare,
	}
	if cloudflare != nil {
		handler.deleteTunnel = cloudflare.DeleteTunnelForIntegration
	}
	return handler
}

func (h *IntegrationHandler) RegisterHandlers(e *core.ServeEvent) {
	// POST /api/integrations/validate
	// Body: { "id": "<record id>" }
	// Validates the credentials of the given integration, updates its status,
	// and writes discovered account info into metadata.
	e.Router.POST("/api/integrations/validate", requireAuth(func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.JSON(400, map[string]string{"error": "invalid request body"})
		}
		if !validID.MatchString(body.ID) {
			return e.JSON(400, map[string]string{"error": "invalid id format"})
		}

		record, err := h.app.FindRecordById("fh_integrations", body.ID)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}
		// A record that is being deleted must not be validated back to active.
		if status := record.GetString("status"); status == integration.StatusDeleting || status == integration.StatusCleanupFailed {
			return e.JSON(409, map[string]string{
				"error":  fmt.Sprintf("integration is not active (status %q)", status),
				"status": status,
			})
		}

		intType := record.GetString("integrationsType")
		name := record.GetString("name")
		credentials := record.GetString("credentials")

		logger := h.app.Logger().With(
			"integrationId", body.ID,
			"integrationName", name,
			"integrationType", intType,
		)
		logger.Info("integration validation requested")

		switch intType {
		case "cloudflare":
			accounts, validateErr := integration.ValidateCloudflare(e.Request.Context(), credentials, logger)
			if validateErr != nil {
				record.Set("status", "invalid")
				if saveErr := h.app.Save(record); saveErr != nil {
					logger.Error("failed to update status to invalid", "error", saveErr)
				} else {
					logger.Info("integration status set to invalid")
				}
				return e.JSON(422, map[string]string{"error": validateErr.Error()})
			}

			record.Set("status", "active")
			record.Set("metadata", integration.WithAccounts(record.Get("metadata"), accounts))
			if saveErr := h.app.Save(record); saveErr != nil {
				logger.Error("failed to update status to active", "error", saveErr)
				return e.JSON(500, map[string]string{"error": "failed to update status"})
			}
			logger.Info("integration validation succeeded, metadata updated", "accountCount", len(accounts))
			return e.JSON(200, map[string]any{
				"message":  "validation successful",
				"status":   "active",
				"accounts": accounts,
			})

		default:
			logger.Warn("unsupported integration type for validation", "type", intType)
			return e.JSON(400, map[string]string{"error": "unsupported integration type: " + intType})
		}
	}))

	// POST /api/integrations/ensure-tunnel
	// Body: { "integrationId": "<id>" }
	// Finds or creates a th_tunnels record (type=cloudflare) for the given integration.
	// Returns { "tunnelId": "<id>" } for the caller to set on fh_proxies.
	e.Router.POST("/api/integrations/ensure-tunnel", requireAuth(func(e *core.RequestEvent) error {
		var body struct {
			IntegrationID string `json:"integrationId"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.JSON(400, map[string]string{"error": "invalid request body"})
		}
		if !validID.MatchString(body.IntegrationID) {
			return e.JSON(400, map[string]string{"error": "invalid integrationId"})
		}

		existing, err := h.app.FindFirstRecordByFilter(
			"th_tunnels",
			fmt.Sprintf(`integrationId = "%s" && type = "cloudflare"`, body.IntegrationID),
		)
		if err == nil {
			return e.JSON(200, map[string]string{"tunnelId": existing.Id})
		}

		collection, err := h.app.FindCollectionByNameOrId("th_tunnels")
		if err != nil {
			return e.JSON(500, map[string]string{"error": "th_tunnels collection not found"})
		}
		record := core.NewRecord(collection)
		record.Set("integrationId", body.IntegrationID)
		record.Set("type", "cloudflare")
		if err := h.app.Save(record); err != nil {
			return e.JSON(500, map[string]string{"error": "failed to create tunnel: " + err.Error()})
		}
		h.app.Logger().Info("Auto-created Cloudflare tunnel", "tunnelId", record.Id, "integrationId", body.IntegrationID)
		return e.JSON(200, map[string]string{"tunnelId": record.Id})
	}))

	// GET /api/integrations
	// Lists integrations for the authenticated user. Credentials are masked and
	// the tunnel token is stripped so no secret leaves the server.
	e.Router.GET("/api/integrations", requireAuth(func(e *core.RequestEvent) error {
		page, perPage := integrationPagination(e)
		search := strings.TrimSpace(e.Request.URL.Query().Get("search"))

		filter := ""
		var params dbx.Params
		if search != "" {
			filter = "name ~ {:s}"
			params = dbx.Params{"s": search}
		}

		records, err := h.app.FindRecordsByFilter(
			"fh_integrations", filter, "-created", perPage, (page-1)*perPage, params,
		)
		if err != nil {
			return e.JSON(500, map[string]string{"error": "failed to list integrations"})
		}

		var total int64
		countQuery := h.app.DB().Select("COUNT(*)").From("fh_integrations")
		if search != "" {
			countQuery = countQuery.Where(dbx.NewExp("name LIKE {:s}", dbx.Params{"s": "%" + search + "%"}))
		}
		if err := countQuery.Row(&total); err != nil {
			return e.JSON(500, map[string]string{"error": "failed to count integrations"})
		}

		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			items = append(items, integrationVO(record))
		}

		return e.JSON(200, map[string]any{
			"page":       page,
			"perPage":    perPage,
			"totalItems": total,
			"totalPages": int(math.Ceil(float64(total) / float64(perPage))),
			"items":      items,
		})
	}))

	// GET /api/integrations/options
	// Minimal list for selectors; contains no secret fields.
	e.Router.GET("/api/integrations/options", requireAuth(func(e *core.RequestEvent) error {
		records, err := h.app.FindRecordsByFilter("fh_integrations", "", "name", 500, 0)
		if err != nil {
			return e.JSON(500, map[string]string{"error": "failed to list integrations"})
		}
		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			items = append(items, map[string]any{
				"id":               record.Id,
				"name":             record.GetString("name"),
				"integrationsType": record.GetString("integrationsType"),
				"status":           record.GetString("status"),
			})
		}
		return e.JSON(200, items)
	}))

	// GET /api/integrations/{id}
	e.Router.GET("/api/integrations/{id}", requireAuth(func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		record, err := h.app.FindRecordById("fh_integrations", id)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}
		return e.JSON(200, integrationVO(record))
	}))

	// POST /api/integrations
	e.Router.POST("/api/integrations", requireAuth(func(e *core.RequestEvent) error {
		var body struct {
			Name             string `json:"name"`
			IntegrationsType string `json:"integrationsType"`
			Credentials      string `json:"credentials"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.JSON(400, map[string]string{"error": "invalid request body"})
		}

		name := strings.TrimSpace(body.Name)
		credentials := strings.TrimSpace(body.Credentials)
		intType := strings.TrimSpace(body.IntegrationsType)
		if intType == "" {
			intType = "cloudflare"
		}
		if name == "" {
			return e.JSON(400, map[string]string{"error": "name is required"})
		}
		if credentials == "" {
			return e.JSON(400, map[string]string{"error": "credentials are required"})
		}
		if intType != "cloudflare" {
			return e.JSON(400, map[string]string{"error": "unsupported integration type: " + intType})
		}

		collection, err := h.app.FindCollectionByNameOrId("fh_integrations")
		if err != nil {
			return e.JSON(500, map[string]string{"error": "fh_integrations collection not found"})
		}
		record := core.NewRecord(collection)
		record.Set("name", name)
		record.Set("integrationsType", intType)
		record.Set("credentials", credentials)
		record.Set("status", "active")
		if err := h.app.Save(record); err != nil {
			return e.JSON(400, map[string]string{"error": err.Error()})
		}

		h.app.Logger().Info("integration created", "integrationId", record.Id, "name", name, "type", intType)
		return e.JSON(200, integrationVO(record))
	}))

	// PATCH /api/integrations/{id}
	// Omitted fields stay unchanged. A blank or masked credentials value keeps
	// the stored token, so the edit form never has to handle the real secret.
	e.Router.PATCH("/api/integrations/{id}", requireAuth(func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		record, err := h.app.FindRecordById("fh_integrations", id)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}

		var body struct {
			Name        *string `json:"name"`
			Credentials *string `json:"credentials"`
		}
		if err := e.BindBody(&body); err != nil {
			return e.JSON(400, map[string]string{"error": "invalid request body"})
		}

		if body.Name != nil {
			name := strings.TrimSpace(*body.Name)
			if name == "" {
				return e.JSON(400, map[string]string{"error": "name is required"})
			}
			record.Set("name", name)
		}
		if body.Credentials != nil {
			credentials := strings.TrimSpace(*body.Credentials)
			if credentials != "" && !isMaskedCredential(credentials) {
				record.Set("credentials", credentials)
				// A new token must be validated again before tunnels are trusted.
				record.Set("status", "active")
			}
		}

		if err := h.app.Save(record); err != nil {
			return e.JSON(400, map[string]string{"error": err.Error()})
		}
		return e.JSON(200, integrationVO(record))
	}))

	// POST /api/integrations/sync-dns
	// Body: { "id": "<record id>" }
	// Reruns CNAME reconciliation for the integration's enabled proxies.
	// Conflicts are reported with a 200 so the UI can show them as details.
	e.Router.POST("/api/integrations/sync-dns", requireAuth(func(e *core.RequestEvent) error {
		var body struct {
			ID string `json:"id"`
		}
		if err := e.BindBody(&body); err != nil || strings.TrimSpace(body.ID) == "" {
			return e.JSON(400, map[string]string{"error": "id is required"})
		}

		record, err := h.app.FindRecordById("fh_integrations", body.ID)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}
		if record.GetString("integrationsType") != "cloudflare" {
			return e.JSON(400, map[string]string{"error": "only cloudflare integrations support DNS sync"})
		}
		// A record that is being torn down must not be reconciled: the CNAMEs
		// were just removed on purpose.
		if status := record.GetString("status"); !integration.IsActiveStatus(status) {
			return e.JSON(409, map[string]string{
				"error":  fmt.Sprintf("integration is not active (status %q)", status),
				"status": status,
			})
		}

		result, syncErr := h.cloudflare.ReconcileDNS(e.Request.Context(), body.ID)
		if syncErr != nil {
			h.app.Logger().Warn("integration sync-dns failed",
				"integrationId", body.ID, "conflicts", result.Conflicts, "errors", result.Errors, "error", syncErr)
			switch {
			case result.Errors > 0:
				// Cloudflare API failures are server errors.
				payload := syncDNSResponse(result)
				payload["error"] = syncErr.Error()
				return e.JSON(500, payload)
			case result.Conflicts == 0:
				// State problems such as "no tunnel yet" are fixable by the user.
				return e.JSON(400, map[string]string{"error": syncErr.Error()})
			}
			// Conflicts alone are a normal outcome: 200 with the hostnames.
		}

		return e.JSON(200, syncDNSResponse(result))
	}))

	// GET /api/integrations/{id}/dns-status
	// Live publish check for one cloudflare integration: per enabled proxy and
	// hostname, whether the tunnel ingress route and the proxied CNAME exist.
	// Never cached. All CF calls happen in the service; this route only maps
	// local/record errors to status codes.
	e.Router.GET("/api/integrations/{id}/dns-status", requireAuth(func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		if !validID.MatchString(id) {
			return e.JSON(400, map[string]string{"error": "invalid id format"})
		}

		record, err := h.app.FindRecordById("fh_integrations", id)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}
		if record.GetString("integrationsType") != "cloudflare" {
			return e.JSON(400, map[string]string{"error": "only cloudflare integrations support publish status"})
		}
		if status := record.GetString("status"); !integration.IsActiveStatus(status) {
			return e.JSON(409, map[string]string{
				"error":  fmt.Sprintf("integration is not active (status %q)", status),
				"status": status,
			})
		}

		result, err := h.cloudflare.CheckPublishStatus(e.Request.Context(), id)
		if err != nil {
			switch {
			case errors.Is(err, integration.ErrIntegrationNoTunnel),
				errors.Is(err, integration.ErrIntegrationNoAccounts):
				return e.JSON(400, map[string]string{"error": err.Error()})
			default:
				h.app.Logger().Error("dns-status failed", "error", err, "integrationId", id)
				return e.JSON(500, map[string]string{"error": "failed to check publish status"})
			}
		}
		return e.JSON(200, result)
	}))

	// DELETE /api/integrations/{id}
	// The request only does the fast, synchronous part: stop cloudflared and
	// remove the CNAMEs this integration created. Then the record is marked
	// "deleting" and the response returns, while the Cloudflare tunnel removal
	// (which needs up to ~3 minutes of retries) runs in the background. The
	// record is kept until that cleanup succeeds because it holds the token.
	// A failure in the synchronous part returns 500 with the failed step and
	// leaves the record untouched.
	e.Router.DELETE("/api/integrations/{id}", requireAuth(func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		record, err := h.app.FindRecordById("fh_integrations", id)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}

		logger := h.app.Logger().With("integrationId", id)
		isCloudflare := record.GetString("integrationsType") == "cloudflare"

		// A record whose teardown already started must go through
		// retry-cleanup instead of a second DELETE.
		if status := record.GetString("status"); status == integration.StatusDeleting || status == integration.StatusCleanupFailed {
			return e.JSON(409, map[string]string{
				"error":  fmt.Sprintf("integration is being deleted (status %q); use retry-cleanup", status),
				"status": status,
			})
		}

		step := ""
		err = runIntegrationTeardown(
			logger,
			func() error {
				step = "terminate"
				if !isCloudflare || h.tunnelProvider == nil {
					return nil
				}
				return h.tunnelProvider.Terminate(id)
			},
			func() (int, error) {
				step = "dns"
				if !isCloudflare {
					return 0, nil
				}
				return h.cloudflare.DeleteDNSForIntegration(e.Request.Context(), id)
			},
			func() error {
				step = "status"
				if !isCloudflare {
					return nil
				}
				// Re-fetch so a concurrent metadata write is not overwritten.
				current, findErr := h.app.FindRecordById("fh_integrations", id)
				if findErr != nil {
					return findErr
				}
				current.Set("status", integration.StatusDeleting)
				return h.app.Save(current)
			},
		)
		if err != nil {
			logger.Error("integration delete failed", "step", step, "error", err)
			return e.JSON(500, map[string]string{
				"error": "failed to " + step + ": " + err.Error(),
				"step":  step,
			})
		}

		if !isCloudflare {
			step = "record"
			if err := h.app.Delete(record); err != nil {
				logger.Error("integration delete failed", "step", step, "error", err)
				return e.JSON(500, map[string]string{
					"error": "failed to " + step + ": " + err.Error(),
					"step":  step,
				})
			}
			logger.Info("integration deleted")
			return e.JSON(200, map[string]string{"message": "integration deleted"})
		}

		h.runCleanupInBackground(id, logger)
		logger.Info("integration deletion started, tunnel cleanup runs in the background")
		return e.JSON(200, map[string]string{
			"message": "integration deletion started",
			"status":  integration.StatusDeleting,
		})
	}))

	// POST /api/integrations/{id}/retry-cleanup
	// Retries the background cleanup of a record whose tunnel removal failed.
	// Only a "cleanup_failed" record is accepted (409 otherwise, 404 when the
	// record is gone). The cleanup runs synchronously so a 200 means the record
	// is really deleted; normally the tunnel is already free by then.
	e.Router.POST("/api/integrations/{id}/retry-cleanup", requireAuth(func(e *core.RequestEvent) error {
		code, body := h.retryCleanup(e.Request.PathValue("id"))
		return e.JSON(code, body)
	}))
}

// syncDNSResponse is the JSON body for POST /api/integrations/sync-dns.
func syncDNSResponse(result integration.DNSResult) map[string]any {
	return map[string]any{
		"created":           result.Created,
		"updated":           result.Updated,
		"noop":              result.Noop,
		"conflicts":         result.Conflicts,
		"errors":            result.Errors,
		"ingressRoutes":     result.IngressRoutes,
		"conflictHostnames": result.ConflictHostnames,
		"details":           result.ErrorDetails,
	}
}

// runIntegrationTeardown runs the synchronous part of a delete in a fixed
// order: stop the tunnel process, remove the DNS records, then mark the record
// as deleting. A failure in any step aborts so the record is kept untouched for
// a retry. The Cloudflare tunnel and the local records are removed later, in
// runIntegrationCleanup.
func runIntegrationTeardown(
	logger *slog.Logger,
	stopTunnel func() error,
	removeDNS func() (int, error),
	markDeleting func() error,
) error {
	if err := stopTunnel(); err != nil {
		return err
	}
	if _, err := removeDNS(); err != nil {
		return err
	}
	return markDeleting()
}

// runIntegrationCleanup runs the post-response cleanup in a fixed order: remove
// the Cloudflare tunnel, drop the tunnel reference from metadata so a retry is
// idempotent, delete the th_tunnels rows, and finally delete the integration
// record. It returns the failed step so the caller can log and persist it.
func runIntegrationCleanup(
	removeTunnel func() error,
	forgetTunnel func() error,
	removeTunnelRows func() error,
	removeRecord func() error,
) (string, error) {
	if err := removeTunnel(); err != nil {
		return "tunnel", err
	}
	if err := forgetTunnel(); err != nil {
		return "record", err
	}
	if err := removeTunnelRows(); err != nil {
		return "record", err
	}
	if err := removeRecord(); err != nil {
		return "record", err
	}
	return "", nil
}

// runCleanupInBackground starts the tunnel/record cleanup without blocking the
// HTTP response. A failure leaves the record in place with status
// cleanup_failed so the user can retry it from the UI.
func (h *IntegrationHandler) runCleanupInBackground(id string, logger *slog.Logger) {
	go func() {
		if step, err := h.cleanupIntegration(id, logger); err != nil {
			logger.Error("integration cleanup failed", "step", step, "error", err)
			h.setIntegrationStatus(id, integration.StatusCleanupFailed, logger)
		}
	}()
}

// cleanupIntegration removes the Cloudflare tunnel and the local records of an
// integration. It returns the failed step, if any.
func (h *IntegrationHandler) cleanupIntegration(id string, logger *slog.Logger) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), integrationCleanupTimeout)
	defer cancel()

	if _, err := h.app.FindRecordById("fh_integrations", id); err != nil {
		// Already gone: nothing left to clean.
		return "", nil
	}

	deleteTunnel := h.deleteTunnel
	if deleteTunnel == nil {
		deleteTunnel = func(context.Context, string) error { return nil }
	}

	step, err := runIntegrationCleanup(
		func() error { return deleteTunnel(ctx, id) },
		func() error { return h.forgetTunnelMetadata(id) },
		func() error { return h.deleteTunnelRows(id) },
		func() error {
			record, findErr := h.app.FindRecordById("fh_integrations", id)
			if findErr != nil {
				return nil
			}
			return h.app.Delete(record)
		},
	)
	if err != nil {
		return step, err
	}
	logger.Info("integration cleanup finished")
	return "", nil
}

// forgetTunnelMetadata drops the tunnel reference from the record metadata.
// Once the tunnel is deleted, a retried cleanup must not call Cloudflare for it
// again, so the reference is cleared before the record itself is removed.
func (h *IntegrationHandler) forgetTunnelMetadata(id string) error {
	record, err := h.app.FindRecordById("fh_integrations", id)
	if err != nil {
		return nil
	}
	meta := sanitizeMetadata(record.Get("metadata"))
	if _, ok := meta["tunnel"]; !ok {
		return nil
	}
	delete(meta, "tunnel")
	record.Set("metadata", meta)
	return h.app.Save(record)
}

// deleteTunnelRows removes the th_tunnels rows that reference the integration.
// The relation has no cascade, so they would stay as orphans otherwise.
func (h *IntegrationHandler) deleteTunnelRows(id string) error {
	rows, err := h.app.FindRecordsByFilter(
		"th_tunnels",
		`type = "cloudflare" && integrationId = {:integrationId}`,
		"", 0, 0,
		map[string]any{"integrationId": id},
	)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := h.app.Delete(row); err != nil {
			return err
		}
	}
	return nil
}

// setIntegrationStatus updates the record status, ignoring a record that
// disappeared in the meantime.
func (h *IntegrationHandler) setIntegrationStatus(id, status string, logger *slog.Logger) {
	record, err := h.app.FindRecordById("fh_integrations", id)
	if err != nil {
		return
	}
	record.Set("status", status)
	if saveErr := h.app.Save(record); saveErr != nil && logger != nil {
		logger.Error("failed to update integration status", "status", status, "error", saveErr)
	}
}

// retryCleanup is the logic behind POST /api/integrations/{id}/retry-cleanup.
// It only accepts a record in cleanup_failed state and returns the HTTP code
// and body for the handler.
func (h *IntegrationHandler) retryCleanup(id string) (int, map[string]any) {
	logger := h.app.Logger().With("integrationId", id, "source", "retry-cleanup")

	record, err := h.app.FindRecordById("fh_integrations", id)
	if err != nil {
		return 404, map[string]any{"error": "integration not found"}
	}

	status := record.GetString("status")
	if status != integration.StatusCleanupFailed {
		return 409, map[string]any{
			"error":  fmt.Sprintf("integration is %q; only cleanup_failed records can retry tunnel cleanup", status),
			"status": status,
		}
	}

	record.Set("status", integration.StatusDeleting)
	if err := h.app.Save(record); err != nil {
		return 500, map[string]any{
			"error": "failed to update status: " + err.Error(),
			"step":  "status",
		}
	}

	logger.Info("integration tunnel cleanup retry requested")
	if step, cleanupErr := h.cleanupIntegration(id, logger); cleanupErr != nil {
		logger.Error("integration cleanup retry failed", "step", step, "error", cleanupErr)
		h.setIntegrationStatus(id, integration.StatusCleanupFailed, logger)
		return 500, map[string]any{
			"error": "failed to " + step + ": " + cleanupErr.Error(),
			"step":  step,
		}
	}

	logger.Info("integration cleanup retry succeeded")
	return 200, map[string]any{"message": "integration deleted"}
}

const maskedCredentialsPrefix = "••••"

// maskCredential returns a display-safe token: only the last four characters.
func maskCredential(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= 4 {
		return maskedCredentialsPrefix
	}
	return maskedCredentialsPrefix + value[len(value)-4:]
}

// isMaskedCredential reports whether the client sent back the masked value
// instead of a real token (the edit form round-trips it).
func isMaskedCredential(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), maskedCredentialsPrefix)
}

// sanitizeMetadata copies metadata into a map and removes the tunnel token.
func sanitizeMetadata(raw any) map[string]any {
	out := make(map[string]any)
	if raw == nil {
		return out
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return out
	}
	if err := json.Unmarshal(encoded, &out); err != nil {
		return make(map[string]any)
	}
	if tunnel, ok := out["tunnel"].(map[string]any); ok {
		delete(tunnel, "token")
	}
	return out
}

// integrationVO is the only shape the HTTP API exposes for an integration.
func integrationVO(record *core.Record) map[string]any {
	return map[string]any{
		"id":               record.Id,
		"name":             record.GetString("name"),
		"integrationsType": record.GetString("integrationsType"),
		"status":           record.GetString("status"),
		"credentials":      maskCredential(record.GetString("credentials")),
		"metadata":         sanitizeMetadata(record.Get("metadata")),
		"created":          record.GetString("created"),
		"updated":          record.GetString("updated"),
	}
}

func integrationPagination(e *core.RequestEvent) (page, perPage int) {
	page, _ = strconv.Atoi(e.Request.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	perPage, _ = strconv.Atoi(e.Request.URL.Query().Get("perPage"))
	if perPage < 1 || perPage > 200 {
		perPage = 10
	}
	return page, perPage
}
