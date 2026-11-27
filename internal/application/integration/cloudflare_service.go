package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

// CloudflareService manages the lifecycle of Cloudflare tunnels and route
// synchronisation for a given integration record.
type CloudflareService struct {
	app    core.App
	logger *slog.Logger
}

func NewCloudflareService(app core.App) *CloudflareService {
	return &CloudflareService{app: app, logger: app.Logger()}
}

// IntegrationMeta is the shape stored in fh_integrations.metadata.
type IntegrationMeta struct {
	Accounts []CloudflareAccount `json:"accounts"`
	Tunnel   *TunnelInfo         `json:"tunnel,omitempty"`
	DNS      []DNSEntry          `json:"dns,omitempty"`
}

// SyncTunnelForProxy is called after a cloudflare proxy is created, updated, or
// deleted. It ensures a tunnel exists for the integration and pushes the current
// full ingress config to Cloudflare.
func (s *CloudflareService) SyncTunnelForProxy(ctx context.Context, integrationID string) error {
	logger := s.logger.With("integrationId", integrationID)

	// 1. Load integration record
	record, err := s.app.FindRecordById("fh_integrations", integrationID)
	if err != nil {
		return fmt.Errorf("find integration: %w", err)
	}
	if status := record.GetString("status"); !IsActiveStatus(status) {
		return fmt.Errorf("integration %s is not active (status %q)", integrationID, status)
	}

	apiToken := record.GetString("credentials")
	if apiToken == "" {
		return fmt.Errorf("integration has no credentials")
	}

	// 2. Parse metadata
	var meta IntegrationMeta
	rawMeta := record.Get("metadata")
	if rawMeta != nil {
		b, _ := json.Marshal(rawMeta)
		_ = json.Unmarshal(b, &meta)
	}

	if len(meta.Accounts) == 0 {
		return fmt.Errorf("integration has no validated accounts; validate first")
	}
	accountID := meta.Accounts[0].ID

	// 3. Ensure tunnel exists
	tunnel, err := EnsureTunnel(ctx, apiToken, accountID, meta.Tunnel, logger)
	if err != nil {
		return fmt.Errorf("ensure tunnel: %w", err)
	}

	// Persist tunnel info back if it was just created
	if meta.Tunnel == nil || meta.Tunnel.ID == "" {
		meta.Tunnel = tunnel
		s.saveMetadata(record, &meta, logger)
	}

	// 4. Collect all enabled cloudflare proxies for this integration. The link
	//     goes fh_proxies.tunnelId → th_tunnels.integrationId; fh_proxies no
	//     longer stores integrationId directly.
	proxies, err := s.collectCloudflareProxies(integrationID)
	if err != nil {
		return err
	}

	// 5. Build ingress routes
	routes := buildIngressRoutes(proxies)

	// 6. Push ingress config to Cloudflare
	if err := SyncIngress(ctx, apiToken, accountID, tunnel.ID, routes, logger); err != nil {
		return err
	}

	// 7. Ensure a proxied CNAME exists for every public hostname, and drop
	//     records whose hostname disappeared. Ingress alone does not route
	//     traffic: without DNS the hostname never reaches the tunnel.
	hostnames := ingressHostnames(routes)

	dnsResult, dnsErr := EnsureDNSCNAMEs(ctx, apiToken, hostnames, tunnel.ID, meta.DNS, logger)
	entries := MergeDNSEntries(dnsResult.Entries, meta.DNS, hostnames)
	meta.DNS = entries
	if saveErr := s.saveMetadata(record, &meta, logger); saveErr != nil {
		logger.Error("failed to persist DNS metadata", "error", saveErr)
	}
	if dnsErr != nil {
		return fmt.Errorf("sync dns: %w", dnsErr)
	}
	return nil
}

// saveMetadata stores meta back into the record's metadata field.
func (s *CloudflareService) saveMetadata(record *core.Record, meta *IntegrationMeta, logger *slog.Logger) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("encode metadata: %w", err)
	}
	var metaMap map[string]any
	if err := json.Unmarshal(raw, &metaMap); err != nil {
		return fmt.Errorf("decode metadata: %w", err)
	}
	record.Set("metadata", metaMap)
	if err := s.app.Save(record); err != nil {
		logger.Error("failed to persist integration metadata", "error", err)
		return fmt.Errorf("save integration metadata: %w", err)
	}
	return nil
}

// collectCloudflareProxies returns the enabled proxies that belong to the
// integration, resolved through th_tunnels.integrationId.
//
// fh_proxies.type is deliberately NOT part of the filter. The tunnel row is the
// single source of truth for the backend: a proxy created from the UI only sets
// tunnelId, so requiring type="cloudflare" silently dropped every UI-created
// proxy and produced an ingress with no routes and no DNS records. Legacy rows
// still get their type backfilled at startup, but it no longer decides routing.
func (s *CloudflareService) collectCloudflareProxies(integrationID string) ([]*core.Record, error) {
	tunnels, err := s.app.FindRecordsByFilter(
		"th_tunnels",
		`type = "cloudflare" && integrationId = {:integrationId}`,
		"", 0, 0,
		map[string]any{"integrationId": integrationID},
	)
	if err != nil {
		return nil, fmt.Errorf("list tunnels: %w", err)
	}
	if len(tunnels) == 0 {
		return nil, nil
	}

	tunnelIDs := make(map[string]struct{}, len(tunnels))
	for _, tunnel := range tunnels {
		tunnelIDs[tunnel.Id] = struct{}{}
	}

	proxies, err := s.app.FindRecordsByFilter(
		"fh_proxies",
		`status = "enabled"`,
		"-created", 0, 0, nil,
	)
	if err != nil {
		return nil, fmt.Errorf("list proxies: %w", err)
	}

	out := make([]*core.Record, 0, len(proxies))
	for _, proxy := range proxies {
		tunnelID := proxy.GetString("tunnelId")
		if tunnelID == "" {
			continue
		}
		if _, ok := tunnelIDs[tunnelID]; ok {
			out = append(out, proxy)
		}
	}
	return out, nil
}

// collectCloudflareHostnames returns every public hostname of the enabled
// cloudflare proxies that belong to the integration.
func (s *CloudflareService) collectCloudflareHostnames(integrationID string) ([]string, error) {
	proxies, err := s.collectCloudflareProxies(integrationID)
	if err != nil {
		return nil, err
	}

	hostnames := make([]string, 0, len(proxies))
	for _, proxy := range proxies {
		for _, hostname := range recordStringSlice(proxy, "customDomains") {
			if hostname != "" {
				hostnames = append(hostnames, hostname)
			}
		}
	}
	return hostnames, nil
}

// recordStringSlice reads a JSON array field without assuming its Go type:
// PocketBase may hand it back as types.JSONRaw, []any, or []string.
func recordStringSlice(record *core.Record, field string) []string {
	raw := record.Get(field)
	if raw == nil {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []string
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil
	}
	return out
}

// ReconcileDNS reruns ingress + CNAME reconciliation for one integration using
// its existing tunnel. It is the retry path behind POST /api/integrations/sync-dns
// and the startup check: routes that are missing from the tunnel configuration
// are pushed, then DNS is reconciled. It returns the per-action counters and any
// conflict or API error details.
func (s *CloudflareService) ReconcileDNS(ctx context.Context, integrationID string) (DNSResult, error) {
	logger := s.logger.With("integrationId", integrationID, "source", "dns-reconcile")

	record, err := s.app.FindRecordById("fh_integrations", integrationID)
	if err != nil {
		return DNSResult{}, fmt.Errorf("find integration: %w", err)
	}
	if status := record.GetString("status"); !IsActiveStatus(status) {
		return DNSResult{}, fmt.Errorf("integration %s is not active (status %q)", integrationID, status)
	}

	apiToken := record.GetString("credentials")
	if apiToken == "" {
		return DNSResult{}, fmt.Errorf("integration has no credentials")
	}

	var meta IntegrationMeta
	if rawMeta := record.Get("metadata"); rawMeta != nil {
		encoded, _ := json.Marshal(rawMeta)
		if err := json.Unmarshal(encoded, &meta); err != nil {
			return DNSResult{}, fmt.Errorf("parse metadata: %w", err)
		}
	}
	if meta.Tunnel == nil || meta.Tunnel.ID == "" {
		return DNSResult{}, fmt.Errorf("integration has no tunnel yet; create a cloudflare proxy first")
	}
	if len(meta.Accounts) == 0 {
		return DNSResult{}, fmt.Errorf("integration has no validated accounts; validate first")
	}
	accountID := meta.Accounts[0].ID

	proxies, err := s.collectCloudflareProxies(integrationID)
	if err != nil {
		return DNSResult{}, err
	}
	routes := buildIngressRoutes(proxies)
	hostnames := ingressHostnames(routes)

	problems := make([]string, 0)

	// 1. Re-push the full ingress config so a hostname deleted from the tunnel
	//    (or never sent because of a past bug) is restored.
	ingressErr := SyncIngress(ctx, apiToken, accountID, meta.Tunnel.ID, routes, logger)
	if ingressErr != nil {
		logger.Warn("cloudflare ingress reconcile failed", "error", ingressErr)
		problems = append(problems, fmt.Sprintf("sync ingress: %v", ingressErr))
	}

	// 2. Reconcile DNS for the same hostnames.
	result, dnsErr := EnsureDNSCNAMEs(ctx, apiToken, hostnames, meta.Tunnel.ID, meta.DNS, logger)
	meta.DNS = MergeDNSEntries(result.Entries, meta.DNS, hostnames)
	if saveErr := s.saveMetadata(record, &meta, logger); saveErr != nil {
		logger.Error("failed to persist DNS metadata", "error", saveErr)
	}
	result.IngressRoutes = len(routes)
	if ingressErr != nil {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, fmt.Sprintf("sync ingress: %v", ingressErr))
	}
	if dnsErr != nil {
		problems = append(problems, dnsErr.Error())
	}
	if len(problems) > 0 {
		return result, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return result, nil
}

// buildIngressRoutes maps every enabled proxy's customDomains to one ingress
// route each. A proxy without a port contributes nothing, matching the old
// inline behaviour.
func buildIngressRoutes(proxies []*core.Record) []IngressRoute {
	routes := make([]IngressRoute, 0, len(proxies))
	for _, p := range proxies {
		domains := recordStringSlice(p, "customDomains")
		if len(domains) == 0 {
			continue
		}
		localIP := p.GetString("localIP")
		if localIP == "" {
			localIP = "127.0.0.1"
		}
		localPort := p.GetString("localPort")
		if localPort == "" {
			continue
		}
		// A Cloudflare public hostname is HTTP(S); honour an explicit https
		// proxyType so TLS backends are not silently downgraded to http.
		scheme := "http"
		if strings.EqualFold(p.GetString("proxyType"), "https") {
			scheme = "https"
		}
		service := fmt.Sprintf("%s://%s:%s", scheme, localIP, localPort)
		for _, hostname := range domains {
			if hostname == "" {
				continue
			}
			routes = append(routes, IngressRoute{Hostname: hostname, Service: service})
		}
	}
	return routes
}

// ingressHostnames returns the public hostnames carried by routes.
func ingressHostnames(routes []IngressRoute) []string {
	hostnames := make([]string, 0, len(routes))
	for _, route := range routes {
		hostnames = append(hostnames, route.Hostname)
	}
	return hostnames
}

// AutoReconcileDNS waits for the tunnel auto-start window and then reconciles
// DNS for every active cloudflare integration. Failures are only logged so a
// Cloudflare outage never blocks startup.
func (s *CloudflareService) AutoReconcileDNS() {
	s.logger.Info("waiting 10s before reconciling cloudflare DNS")
	time.Sleep(10 * time.Second)
	s.ReconcileAllDNS(context.Background())
}

// ReconcileAllDNS reconciles DNS for all active cloudflare integrations.
func (s *CloudflareService) ReconcileAllDNS(ctx context.Context) {
	records, err := s.app.FindRecordsByFilter(
		"fh_integrations",
		`integrationsType = "cloudflare" && status = "active"`,
		"-created", 0, 0, nil,
	)
	if err != nil {
		s.logger.Error("cloudflare DNS reconcile: failed to list integrations", "error", err)
		return
	}

	for _, record := range records {
		result, reconcileErr := s.ReconcileDNS(ctx, record.Id)
		if reconcileErr != nil {
			s.logger.Warn("cloudflare DNS reconcile failed",
				"integrationId", record.Id, "error", reconcileErr)
			continue
		}
		s.logger.Info("cloudflare DNS reconcile done",
			"integrationId", record.Id,
			"created", result.Created,
			"updated", result.Updated,
			"noop", result.Noop,
			"conflicts", result.Conflicts,
			"errors", result.Errors,
		)
	}
}

// DeleteDNSForIntegration removes the CNAMEs recorded in metadata that still
// point at this integration's tunnel. It is called right before the integration
// record is deleted so no orphan tunnel routes are left behind.
func (s *CloudflareService) DeleteDNSForIntegration(ctx context.Context, integrationID string) (int, error) {
	logger := s.logger.With("integrationId", integrationID, "source", "dns-delete")

	record, err := s.app.FindRecordById("fh_integrations", integrationID)
	if err != nil {
		return 0, fmt.Errorf("find integration: %w", err)
	}

	var meta IntegrationMeta
	if rawMeta := record.Get("metadata"); rawMeta != nil {
		encoded, _ := json.Marshal(rawMeta)
		if err := json.Unmarshal(encoded, &meta); err != nil {
			return 0, fmt.Errorf("parse metadata: %w", err)
		}
	}
	if meta.Tunnel == nil || meta.Tunnel.ID == "" || len(meta.DNS) == 0 {
		logger.Info("cloudflare DNS delete: no recorded CNAMEs to remove")
		return 0, nil
	}

	apiToken := record.GetString("credentials")
	if apiToken == "" {
		// Without a token the recorded records cannot be verified or removed.
		logger.Warn("cloudflare DNS delete: integration has no credentials, skipping DNS cleanup",
			"recorded", len(meta.DNS))
		return 0, nil
	}

	return DeleteDNSCNAMEs(ctx, apiToken, meta.Tunnel.ID, meta.DNS, logger)
}

// WithAccounts replaces only the accounts list in an integration's metadata,
// keeping the tunnel and DNS entries that are needed to clean up routes later.
// The returned map is always writable: metadata may be nil, a JSON null, or
// some non-object value, and decoding those into a map leaves it nil.
func WithAccounts(raw any, accounts []CloudflareAccount) map[string]any {
	meta := make(map[string]any)
	if raw != nil {
		if encoded, err := json.Marshal(raw); err == nil {
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err == nil && decoded != nil {
				meta = decoded
			}
		}
	}
	meta["accounts"] = accounts
	return meta
}

// Tunnel deletion retry policy. Cloudflare keeps reporting "active
// connections" for roughly a minute after cloudflared exits, so the delete is
// retried with a delay. The full window is 12 × 15s = 3 minutes, which also
// covers Cloudflare's observed ~60s release time with margin. The delete runs
// in the background, so the delay never blocks an HTTP response. Both values
// are variables so tests can shrink the delay.
var (
	tunnelDeleteMaxAttempts = 12
	tunnelDeleteRetryDelay  = 15 * time.Second
)

// isTunnelDeleteRetryable reports whether the error means the tunnel still has
// connected replicas and is worth retrying. Other errors (bad token, unknown
// tunnel) are not retried.
func isTunnelDeleteRetryable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "active connections") || strings.Contains(msg, "active connection")
}

// isTunnelGone reports whether the error means the tunnel is already absent.
// A retried cleanup must treat that as success instead of failing forever.
func isTunnelGone(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "status 404")
}

// deleteTunnelWithRetry retries the "active connections" case with a delay and
// returns the last error when every attempt fails. Non-retryable errors are
// returned immediately.
func deleteTunnelWithRetry(
	ctx context.Context,
	tunnelID string,
	logger *slog.Logger,
	attempts int,
	delay time.Duration,
	deleteFn func() error,
) error {
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		err := deleteFn()
		if err == nil {
			logger.Info("cloudflare tunnel deleted", "tunnelId", tunnelID, "attempt", attempt)
			return nil
		}
		lastErr = err

		if isTunnelGone(err) {
			logger.Info("cloudflare tunnel already gone", "tunnelId", tunnelID, "attempt", attempt)
			return nil
		}

		if !isTunnelDeleteRetryable(err) {
			logger.Warn("cloudflare tunnel delete failed without retry",
				"tunnelId", tunnelID, "attempt", attempt, "error", err)
			return err
		}
		if attempt == attempts {
			break
		}

		logger.Info("cloudflare tunnel still has active connections, retrying",
			"tunnelId", tunnelID, "attempt", attempt, "retryIn", delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}

	return fmt.Errorf("delete tunnel %q after %d attempts: %w", tunnelID, attempts, lastErr)
}

// DeleteTunnelForIntegration removes the tunnel recorded in the integration's
// metadata. A missing tunnel is not an error. Retryable "active connections"
// failures are retried with a delay; any final failure is returned so the
// caller can log it while still deleting the record.
func (s *CloudflareService) DeleteTunnelForIntegration(ctx context.Context, integrationID string) error {
	logger := s.logger.With("integrationId", integrationID, "source", "tunnel-delete")

	record, err := s.app.FindRecordById("fh_integrations", integrationID)
	if err != nil {
		return fmt.Errorf("find integration: %w", err)
	}

	var meta IntegrationMeta
	if rawMeta := record.Get("metadata"); rawMeta != nil {
		encoded, _ := json.Marshal(rawMeta)
		if err := json.Unmarshal(encoded, &meta); err != nil {
			return fmt.Errorf("parse metadata: %w", err)
		}
	}
	if meta.Tunnel == nil || meta.Tunnel.ID == "" {
		logger.Info("cloudflare tunnel delete: no recorded tunnel, skipped")
		return nil
	}
	if len(meta.Accounts) == 0 {
		return fmt.Errorf("integration metadata has no account for tunnel %q", meta.Tunnel.ID)
	}
	apiToken := record.GetString("credentials")
	if apiToken == "" {
		return fmt.Errorf("integration has no credentials")
	}
	accountID := meta.Accounts[0].ID
	tunnelID := meta.Tunnel.ID

	return deleteTunnelWithRetry(ctx, tunnelID, logger, tunnelDeleteMaxAttempts, tunnelDeleteRetryDelay, func() error {
		return DeleteTunnel(ctx, apiToken, accountID, tunnelID)
	})
}
