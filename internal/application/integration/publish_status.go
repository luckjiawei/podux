package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Publish states reported by CheckPublishStatus.
const (
	PublishStateOK         = "ok"
	PublishStateMissing    = "missing"
	PublishStateMismatch   = "mismatch"
	PublishStateNotProxied = "not-proxied"
	PublishStateUnknown    = "unknown"
)

// Sentinel errors let the handler answer 400 for a fixable local state instead
// of a 500. Cloudflare API failures are not returned as errors: they are
// recorded per hostname so the UI can still render the other checks.
var (
	ErrIntegrationNoTunnel   = errors.New("integration has no tunnel yet; create a cloudflare proxy first")
	ErrIntegrationNoAccounts = errors.New("integration has no validated accounts; validate first")
)

// PublishStatusItem is the live publish state of one public hostname.
type PublishStatusItem struct {
	ProxyID        string `json:"proxyId"`
	ProxyName      string `json:"proxyName"`
	Hostname       string `json:"hostname"`
	IngressState   string `json:"ingressState"`
	DNSState       string `json:"dnsState"`
	ExpectedTarget string `json:"expectedTarget"`
	ActualTarget   string `json:"actualTarget"`
	ErrorKind      string `json:"errorKind,omitempty"` // permission | zone | network | unknown
	Error          string `json:"error,omitempty"`
	CheckedAt      string `json:"checkedAt"`
}

// PublishStatusResult is the response of GET /api/integrations/{id}/dns-status.
type PublishStatusResult struct {
	IntegrationID string              `json:"integrationId"`
	TunnelID      string              `json:"tunnelId"`
	CheckedAt     string              `json:"checkedAt"`
	Items         []PublishStatusItem `json:"items"`
}

// CheckPublishStatus queries Cloudflare live (never cached) and reports, for
// every hostname of every enabled proxy, whether the tunnel ingress route and
// the proxied CNAME are in place.
//
// It reads the tunnel configuration once per call, then performs one DNS lookup
// per hostname. Cloudflare errors become per-hostname state=unknown + errorKind
// so a partial failure still returns a useful response.
func (s *CloudflareService) CheckPublishStatus(ctx context.Context, integrationID string) (PublishStatusResult, error) {
	result := PublishStatusResult{IntegrationID: integrationID, Items: []PublishStatusItem{}}

	record, err := s.app.FindRecordById("fh_integrations", integrationID)
	if err != nil {
		return result, fmt.Errorf("find integration: %w", err)
	}

	apiToken := record.GetString("credentials")
	if apiToken == "" {
		return result, fmt.Errorf("integration has no credentials")
	}

	var meta IntegrationMeta
	if rawMeta := record.Get("metadata"); rawMeta != nil {
		encoded, _ := json.Marshal(rawMeta)
		if err := json.Unmarshal(encoded, &meta); err != nil {
			return result, fmt.Errorf("parse metadata: %w", err)
		}
	}
	if meta.Tunnel == nil || meta.Tunnel.ID == "" {
		return result, ErrIntegrationNoTunnel
	}
	if len(meta.Accounts) == 0 {
		return result, ErrIntegrationNoAccounts
	}
	accountID := meta.Accounts[0].ID

	checkedAt := time.Now().UTC().Format(time.RFC3339)
	result.TunnelID = meta.Tunnel.ID
	result.CheckedAt = checkedAt
	expectedTarget := TunnelCNAMETarget(meta.Tunnel.ID)

	proxies, err := s.collectCloudflareProxies(integrationID)
	if err != nil {
		return result, err
	}

	// One tunnel-configuration read covers every proxy in this integration.
	ingressHosts, ingressErr := fetchIngressHostnames(ctx, apiToken, accountID, meta.Tunnel.ID)
	ingressState := PublishStateOK
	ingressKind, ingressMsg := "", ""
	if ingressErr != nil {
		ingressState = PublishStateUnknown
		ingressKind = cloudflareErrorKind(ingressErr)
		ingressMsg = ingressErr.Error()
	}

	for _, proxy := range proxies {
		for _, hostname := range recordStringSlice(proxy, "customDomains") {
			if hostname == "" {
				continue
			}

			item := PublishStatusItem{
				ProxyID:        proxy.Id,
				ProxyName:      proxy.GetString("name"),
				Hostname:       hostname,
				IngressState:   ingressState,
				DNSState:       PublishStateUnknown,
				ExpectedTarget: expectedTarget,
				CheckedAt:      checkedAt,
			}
			if ingressErr != nil {
				item.ErrorKind = ingressKind
				item.Error = ingressMsg
			}
			if ingressState == PublishStateOK {
				if _, ok := ingressHosts[normalizeHostname(hostname)]; ok {
					item.IngressState = PublishStateOK
				} else {
					item.IngressState = PublishStateMissing
				}
			}

			state, actual, dnsErr := lookupDNSState(ctx, apiToken, hostname, meta.Tunnel.ID)
			item.DNSState = state
			item.ActualTarget = actual
			if dnsErr != nil {
				item.DNSState = PublishStateUnknown
				kind := classifyZoneError(dnsErr)
				item.ErrorKind = mergeErrorKind(item.ErrorKind, kind)
				if item.Error != "" {
					item.Error += "; "
				}
				item.Error += dnsErr.Error()
			}

			result.Items = append(result.Items, item)
		}
	}

	return result, nil
}

// fetchIngressHostnames returns the set of hostnames currently present in the
// tunnel configuration (the catch-all entry has no hostname and is ignored).
func fetchIngressHostnames(ctx context.Context, apiToken, accountID, tunnelID string) (map[string]struct{}, error) {
	path := fmt.Sprintf("/accounts/%s/cfd_tunnel/%s/configurations",
		url.PathEscape(accountID), url.PathEscape(tunnelID))
	raw, err := cfRequest(ctx, apiToken, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	var config struct {
		Config struct {
			Ingress []struct {
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"config"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &config); err != nil {
			return nil, fmt.Errorf("decode tunnel configuration: %w", err)
		}
	}

	hosts := make(map[string]struct{}, len(config.Config.Ingress))
	for _, entry := range config.Config.Ingress {
		if entry.Hostname == "" {
			continue
		}
		hosts[normalizeHostname(entry.Hostname)] = struct{}{}
	}
	return hosts, nil
}

// lookupDNSState resolves the zone and fetches the records for one hostname.
func lookupDNSState(ctx context.Context, apiToken, hostname, tunnelID string) (string, string, error) {
	zoneID, _, err := findZone(ctx, apiToken, hostname)
	if err != nil {
		return PublishStateUnknown, "", err
	}

	path := fmt.Sprintf("/zones/%s/dns_records?name=%s",
		url.PathEscape(zoneID), url.QueryEscape(hostname))
	raw, err := cfRequest(ctx, apiToken, http.MethodGet, path, nil)
	if err != nil {
		return PublishStateUnknown, "", err
	}

	var records []DNSRecord
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &records); err != nil {
			return PublishStateUnknown, "", fmt.Errorf("decode DNS records for %q: %w", hostname, err)
		}
	}
	state, actual := evaluateDNSRecords(hostname, tunnelID, records)
	return state, actual, nil
}

// evaluateDNSRecords compares the records that occupy hostname with the CNAME
// Podux expects. A correct proxied CNAME wins even if duplicate records exist.
func evaluateDNSRecords(hostname, tunnelID string, records []DNSRecord) (state, actualTarget string) {
	want := normalizeHostname(hostname)
	expected := normalizeHostname(TunnelCNAMETarget(tunnelID))

	matching := make([]DNSRecord, 0, len(records))
	for _, record := range records {
		if normalizeHostname(record.Name) == want {
			matching = append(matching, record)
		}
	}
	if len(matching) == 0 {
		return PublishStateMissing, ""
	}

	pointsAtTunnel := func(record DNSRecord) bool {
		return strings.EqualFold(record.Type, "CNAME") &&
			normalizeHostname(record.Content) == expected
	}

	for _, record := range matching {
		if pointsAtTunnel(record) && record.Proxied {
			return PublishStateOK, record.Content
		}
	}
	for _, record := range matching {
		if pointsAtTunnel(record) {
			return PublishStateNotProxied, record.Content
		}
	}
	return PublishStateMismatch, matching[0].Content
}

// classifyZoneError separates "the token cannot see this zone" from API errors
// so the UI can suggest checking the token's Zone:Read scope.
func classifyZoneError(err error) string {
	if err == nil {
		return ""
	}
	if strings.Contains(err.Error(), "no Cloudflare zone found") {
		return "zone"
	}
	return cloudflareErrorKind(err)
}

// mergeErrorKind keeps the most actionable kind when ingress and DNS checks both
// fail: permission first, then zone, then network, then unknown.
func mergeErrorKind(current, next string) string {
	if next == "" {
		return current
	}
	if current == "" {
		return next
	}
	rank := map[string]int{"permission": 4, "zone": 3, "network": 2, "unknown": 1}
	if rank[next] > rank[current] {
		return next
	}
	return current
}
