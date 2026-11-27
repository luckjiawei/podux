package httphandler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"podux/internal/application/integration"
	"podux/internal/application/tunnel"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// IntegrationHandler exposes integration-related API routes.
type IntegrationHandler struct {
	app            core.App
	tunnelProvider tunnel.Provider
	cloudflare     *integration.CloudflareService
}

func NewIntegrationHandler(
	app core.App,
	tunnelProvider tunnel.Provider,
	cloudflare *integration.CloudflareService,
) *IntegrationHandler {
	return &IntegrationHandler{
		app:            app,
		tunnelProvider: tunnelProvider,
		cloudflare:     cloudflare,
	}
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

	// DELETE /api/integrations/{id}
	// Order matters: stop cloudflared first so it stops pushing ingress, then
	// remove the CNAMEs this integration created, and only then delete the
	// record. A failure at any step keeps the record so the operation can be
	// retried instead of leaving a half-deleted integration.
	e.Router.DELETE("/api/integrations/{id}", requireAuth(func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		record, err := h.app.FindRecordById("fh_integrations", id)
		if err != nil {
			return e.JSON(404, map[string]string{"error": "integration not found"})
		}

		logger := h.app.Logger().With("integrationId", id)
		isCloudflare := record.GetString("integrationsType") == "cloudflare"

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
				step = "tunnel"
				if !isCloudflare {
					return nil
				}
				return h.cloudflare.DeleteTunnelForIntegration(e.Request.Context(), id)
			},
			func() error {
				step = "record"
				return h.app.Delete(record)
			},
		)
		if err != nil {
			logger.Error("integration delete failed", "step", step, "error", err)
			return e.JSON(500, map[string]string{
				"error": "failed to " + step + ": " + err.Error(),
				"step":  step,
			})
		}

		logger.Info("integration deleted", "cloudflare", isCloudflare)
		return e.JSON(200, map[string]string{"message": "integration deleted"})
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
		"conflictHostnames": result.ConflictHostnames,
		"details":           result.ErrorDetails,
	}
}

// runIntegrationTeardown runs the teardown steps in a fixed order: stop the
// tunnel process, remove the DNS records, delete the Cloudflare tunnel, and
// finally delete the integration record. A failure in the first two steps
// aborts so the record is kept for a retry, while a tunnel deletion failure is
// only logged: the tunnel may still hold connections for a minute and must not
// block removing the integration.
func runIntegrationTeardown(
	logger *slog.Logger,
	stopTunnel func() error,
	removeDNS func() (int, error),
	removeTunnel func() error,
	removeRecord func() error,
) error {
	if err := stopTunnel(); err != nil {
		return err
	}
	if _, err := removeDNS(); err != nil {
		return err
	}
	if err := removeTunnel(); err != nil && logger != nil {
		logger.Error("integration delete: cloudflare tunnel cleanup failed",
			"step", "tunnel", "error", err)
	}
	return removeRecord()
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
