// Package integration provides validation helpers for external service integrations.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// CloudflareAccount holds the identifier and display name of a Cloudflare account
// returned by the /v4/accounts endpoint.
type CloudflareAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Integration status values stored in fh_integrations.status.
const (
	StatusActive  = "active"
	StatusInvalid = "invalid"
	StatusExpired = "expired"
	// StatusDeleting marks a record whose teardown started: the cloudflared
	// process is stopped and DNS is cleaned up, while the Cloudflare tunnel is
	// removed in the background. The record is kept because the cleanup still
	// needs its API token.
	StatusDeleting = "deleting"
	// StatusCleanupFailed marks a record whose background cleanup gave up. The
	// record is kept so the user can retry the tunnel removal.
	StatusCleanupFailed = "cleanup_failed"
)

// IsActiveStatus reports whether an integration status can back tunnels, DNS
// reconciliation and proxy sync. Records that are being deleted (deleting or
// cleanup_failed) must never be treated as live.
func IsActiveStatus(status string) bool {
	return status == StatusActive
}

// maskToken returns a redacted representation of a credential token safe for
// logging. Only the last four characters are kept, e.g. "••••82cc", so a log
// line never reveals the token prefix.
func maskToken(token string) string {
	if len(token) <= 4 {
		return "••••"
	}
	return "••••" + token[len(token)-4:]
}

// ValidateCloudflare calls GET /v4/accounts to verify the token and returns
// the list of accessible accounts. The caller should persist the result in
// the record metadata.
func ValidateCloudflare(ctx context.Context, token string, logger *slog.Logger) ([]CloudflareAccount, error) {
	logger.Info("cloudflare validation started", "token", maskToken(token))

	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet,
		"https://api.cloudflare.com/client/v4/accounts",
		nil,
	)
	if err != nil {
		logger.Error("cloudflare: failed to build request", "error", err)
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Error("cloudflare: network error", "error", err)
		return nil, fmt.Errorf("network error: %w", err)
	}
	defer resp.Body.Close()

	logger.Debug("cloudflare API response received", "statusCode", resp.StatusCode)

	var body struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		logger.Error("cloudflare: failed to decode response", "error", err)
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if !body.Success {
		if len(body.Errors) > 0 {
			err := fmt.Errorf("cloudflare: %s (code %d)", body.Errors[0].Message, body.Errors[0].Code)
			logger.Warn("cloudflare validation rejected",
				"code", body.Errors[0].Code,
				"message", body.Errors[0].Message,
				"token", maskToken(token),
			)
			return nil, err
		}
		logger.Warn("cloudflare validation failed without details", "token", maskToken(token))
		return nil, fmt.Errorf("cloudflare validation failed")
	}

	accounts := make([]CloudflareAccount, 0, len(body.Result))
	for _, a := range body.Result {
		accounts = append(accounts, CloudflareAccount{ID: a.ID, Name: a.Name})
	}

	logger.Info("cloudflare validation passed",
		"accountCount", len(accounts),
		"token", maskToken(token),
	)
	return accounts, nil
}
