package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// cloudflareAPIBase is the base URL of the Cloudflare v4 API. It is a variable
// so tests could point it at a stub; production code never changes it.
var cloudflareAPIBase = "https://api.cloudflare.com/client/v4"

// DNSRecord is the subset of a Cloudflare DNS record that Podux manages.
type DNSRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type,omitempty"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content,omitempty"`
	Proxied bool   `json:"proxied,omitempty"`
	TTL     int    `json:"ttl,omitempty"`
}

// DNSEntry is a managed CNAME persisted in fh_integrations.metadata. It lets a
// later sync remove a record whose hostname disappeared from every proxy.
type DNSEntry struct {
	Hostname string `json:"hostname"`
	ZoneID   string `json:"zoneId"`
	ZoneName string `json:"zoneName"`
	RecordID string `json:"recordId"`
}

// DNS plan actions.
const (
	DNSActionCreate   = "create"
	DNSActionUpdate   = "update"
	DNSActionNoop     = "noop"
	DNSActionConflict = "conflict"
)

// zoneLookupAttempts is how many parent labels are tried when resolving a zone
// (a.b.example.com → a.b.example.com, b.example.com, example.com, ...).
const zoneLookupAttempts = 4

// TunnelCNAMETarget returns the CNAME target Cloudflare expects for a tunnel.
func TunnelCNAMETarget(tunnelID string) string {
	return strings.TrimSuffix(strings.TrimSpace(tunnelID), ".") + ".cfargotunnel.com"
}

func normalizeHostname(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// ZoneCandidates returns the DNS names to query for the zone of hostname,
// starting with the full hostname and stripping one leftmost label at a time.
// Names with fewer than two labels are not returned. At most maxAttempts
// candidates are returned; a value <= 0 falls back to the default.
func ZoneCandidates(hostname string, maxAttempts int) []string {
	if maxAttempts <= 0 {
		maxAttempts = zoneLookupAttempts
	}
	host := normalizeHostname(hostname)
	if host == "" {
		return nil
	}
	labels := strings.Split(host, ".")
	var candidates []string
	for i := 0; i < len(labels) && len(candidates) < maxAttempts; i++ {
		if len(labels)-i < 2 {
			break
		}
		candidates = append(candidates, strings.Join(labels[i:], "."))
	}
	return candidates
}

// DNSPlan is the decision for one hostname.
type DNSPlan struct {
	Hostname string
	Action   string
	Target   string
	RecordID string      // existing record to update (empty when creating)
	Existing []DNSRecord // records that occupy the name
}

// DNSResult summarises one DNS reconcile run.
type DNSResult struct {
	Entries           []DNSEntry
	Created           int
	Updated           int
	Noop              int
	Conflicts         int
	Errors            int
	IngressRoutes     int
	ConflictHostnames []string
	ErrorDetails      []string
}

// PlanDNSRecord decides what to do with hostname so that it points at the
// tunnel: create a missing CNAME, update the proxy/TTL flags of our own CNAME,
// leave an already-correct CNAME alone, or report a conflict when the name is
// taken by a different record (an A record, another tunnel, ...). Conflicting
// records are never overwritten.
func PlanDNSRecord(hostname, tunnelID string, existing []DNSRecord) DNSPlan {
	target := TunnelCNAMETarget(tunnelID)
	want := normalizeHostname(hostname)
	plan := DNSPlan{
		Hostname: want,
		Action:   DNSActionCreate,
		Target:   target,
	}

	matches := make([]DNSRecord, 0, len(existing))
	for _, rec := range existing {
		if normalizeHostname(rec.Name) == want {
			matches = append(matches, rec)
		}
	}
	if len(matches) == 0 {
		return plan
	}

	plan.Existing = matches
	if len(matches) == 1 {
		rec := matches[0]
		if strings.EqualFold(rec.Type, "CNAME") && normalizeHostname(rec.Content) == normalizeHostname(target) {
			plan.RecordID = rec.ID
			if rec.Proxied && rec.TTL == 1 {
				plan.Action = DNSActionNoop
			} else {
				plan.Action = DNSActionUpdate
			}
			return plan
		}
	}

	plan.Action = DNSActionConflict
	return plan
}

// DNSRecordDeletable reports whether an existing record is a CNAME owned by
// Podux (it points at the tunnel target) and its hostname is no longer wanted.
// Records pointing somewhere else are left untouched.
func DNSRecordDeletable(record DNSRecord, desiredHostnames []string, tunnelID string) bool {
	if !strings.EqualFold(record.Type, "CNAME") {
		return false
	}
	if normalizeHostname(record.Content) != normalizeHostname(TunnelCNAMETarget(tunnelID)) {
		return false
	}
	for _, host := range desiredHostnames {
		if normalizeHostname(host) == normalizeHostname(record.Name) {
			return false
		}
	}
	return true
}

type cfAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// cfRequestError keeps the HTTP status and Cloudflare error code a plain string
// would lose, so callers can tell a permission failure from a real conflict.
type cfRequestError struct {
	StatusCode int
	Code       int
	Message    string
}

func (e *cfRequestError) Error() string {
	if e.Message != "" && e.Code != 0 {
		return fmt.Sprintf("cloudflare: %s (code %d)", e.Message, e.Code)
	}
	if e.Message != "" {
		return "cloudflare: " + e.Message
	}
	return fmt.Sprintf("cloudflare: request failed (status %d)", e.StatusCode)
}

// cloudflareErrorKind classifies a Cloudflare request error for the UI:
// "permission", "network", "unknown" (empty when err is nil).
func cloudflareErrorKind(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *cfRequestError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "permission"
		}
		switch apiErr.Code {
		case 9109, 10000, 10001, 6103, 6003:
			// 9109/10000/10001: unauthorized/authentication, 6103/6003: bad token headers.
			return "permission"
		}
		lower := strings.ToLower(apiErr.Message)
		if strings.Contains(lower, "unauthorized") || strings.Contains(lower, "authentication") ||
			strings.Contains(lower, "permission") || strings.Contains(lower, "forbidden") {
			return "permission"
		}
		return "unknown"
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) || strings.Contains(err.Error(), "network error") {
		return "network"
	}
	return "unknown"
}

// cfRequest performs one Cloudflare API call and returns its raw result.
func cfRequest(ctx context.Context, apiToken, method, path string, body any) (json.RawMessage, error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		payload = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, cloudflareAPIBase+path, payload)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("network error: %w", err)
	}
	defer resp.Body.Close()

	var envelope struct {
		Success bool            `json:"success"`
		Errors  []cfAPIError    `json:"errors"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if !envelope.Success {
		if len(envelope.Errors) > 0 {
			first := envelope.Errors[0]
			return nil, &cfRequestError{StatusCode: resp.StatusCode, Code: first.Code, Message: first.Message}
		}
		return nil, &cfRequestError{StatusCode: resp.StatusCode}
	}
	return envelope.Result, nil
}

// findZone resolves the Cloudflare zone that owns hostname by trying the
// hostname itself and its parent domains in order.
func findZone(ctx context.Context, apiToken, hostname string) (id, name string, err error) {
	candidates := ZoneCandidates(hostname, zoneLookupAttempts)
	if len(candidates) == 0 {
		return "", "", fmt.Errorf("invalid hostname %q", hostname)
	}

	for _, candidate := range candidates {
		raw, reqErr := cfRequest(ctx, apiToken, http.MethodGet, "/zones?name="+url.QueryEscape(candidate), nil)
		if reqErr != nil {
			return "", "", fmt.Errorf("look up zone %q: %w", candidate, reqErr)
		}
		var zones []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if len(raw) > 0 {
			if decodeErr := json.Unmarshal(raw, &zones); decodeErr != nil {
				return "", "", fmt.Errorf("decode zones for %q: %w", candidate, decodeErr)
			}
		}
		for _, zone := range zones {
			if normalizeHostname(zone.Name) == candidate {
				return zone.ID, zone.Name, nil
			}
		}
	}

	return "", "", fmt.Errorf(
		"no Cloudflare zone found for %q (tried %s); check that the API token has Zone:Read access to this domain",
		hostname, strings.Join(candidates, ", "),
	)
}

// MergeDNSEntries combines a fresh sync result with previously managed entries.
// A hostname that is still wanted but was not confirmed in this run keeps its
// old entry, so a later sync can still find (and clean up) that record.
func MergeDNSEntries(current, previous []DNSEntry, wantedHostnames []string) []DNSEntry {
	wanted := make(map[string]struct{}, len(wantedHostnames))
	for _, hostname := range wantedHostnames {
		wanted[normalizeHostname(hostname)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(current))
	merged := make([]DNSEntry, 0, len(current)+len(previous))
	for _, entry := range current {
		seen[normalizeHostname(entry.Hostname)] = struct{}{}
		merged = append(merged, entry)
	}
	for _, entry := range previous {
		hostname := normalizeHostname(entry.Hostname)
		if _, ok := wanted[hostname]; !ok {
			continue
		}
		if _, ok := seen[hostname]; ok {
			continue
		}
		merged = append(merged, entry)
	}
	return merged
}

func normalizeHostnames(hostnames []string) []string {
	seen := make(map[string]struct{}, len(hostnames))
	out := make([]string, 0, len(hostnames))
	for _, host := range hostnames {
		normalized := normalizeHostname(host)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func formatExistingRecords(records []DNSRecord) string {
	parts := make([]string, 0, len(records))
	for _, rec := range records {
		parts = append(parts, fmt.Sprintf("%s %s -> %s", rec.Type, rec.Name, rec.Content))
	}
	if len(parts) == 0 {
		return "unknown record"
	}
	return strings.Join(parts, ", ")
}

// EnsureDNSCNAMEs creates or fixes a proxied CNAME for every hostname, pointing
// at <tunnelID>.cfargotunnel.com, and removes CNAMEs recorded in previous that
// are no longer wanted. Conflicts are reported in the returned error; the
// remaining hostnames are still processed.
func EnsureDNSCNAMEs(
	ctx context.Context,
	apiToken string,
	hostnames []string,
	tunnelID string,
	previous []DNSEntry,
	logger *slog.Logger,
) (DNSResult, error) {
	result := DNSResult{Entries: make([]DNSEntry, 0, len(hostnames))}
	if tunnelID == "" {
		return result, fmt.Errorf("missing tunnel id")
	}
	desired := normalizeHostnames(hostnames)
	target := TunnelCNAMETarget(tunnelID)
	entries := make([]DNSEntry, 0, len(desired))
	problems := make([]string, 0)

	addError := func(detail string) {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, detail)
		problems = append(problems, detail)
	}

	for _, hostname := range desired {
		zoneID, zoneName, err := findZone(ctx, apiToken, hostname)
		if err != nil {
			addError(err.Error())
			continue
		}

		raw, err := cfRequest(
			ctx, apiToken, http.MethodGet,
			fmt.Sprintf("/zones/%s/dns_records?name=%s", url.PathEscape(zoneID), url.QueryEscape(hostname)),
			nil,
		)
		if err != nil {
			addError(fmt.Sprintf("list DNS records for %q: %v", hostname, err))
			continue
		}
		var existing []DNSRecord
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &existing); err != nil {
				addError(fmt.Sprintf("decode DNS records for %q: %v", hostname, err))
				continue
			}
		}

		plan := PlanDNSRecord(hostname, tunnelID, existing)
		switch plan.Action {
		case DNSActionNoop:
			result.Noop++
			entries = append(entries, DNSEntry{
				Hostname: hostname, ZoneID: zoneID, ZoneName: zoneName, RecordID: plan.RecordID,
			})
			logger.Debug("cloudflare DNS record already correct", "hostname", hostname, "zone", zoneName)

		case DNSActionCreate:
			created, err := writeCNAMERecord(ctx, apiToken, http.MethodPost,
				fmt.Sprintf("/zones/%s/dns_records", url.PathEscape(zoneID)),
				hostname, target,
			)
			if err != nil {
				addError(fmt.Sprintf("create DNS record for %q: %v", hostname, err))
				continue
			}
			result.Created++
			entries = append(entries, DNSEntry{
				Hostname: hostname, ZoneID: zoneID, ZoneName: zoneName, RecordID: created.ID,
			})
			logger.Info("cloudflare DNS record created", "hostname", hostname, "target", target)

		case DNSActionUpdate:
			updated, err := writeCNAMERecord(ctx, apiToken, http.MethodPut,
				fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(plan.RecordID)),
				hostname, target,
			)
			if err != nil {
				addError(fmt.Sprintf("update DNS record for %q: %v", hostname, err))
				continue
			}
			recordID := updated.ID
			if recordID == "" {
				recordID = plan.RecordID
			}
			result.Updated++
			entries = append(entries, DNSEntry{
				Hostname: hostname, ZoneID: zoneID, ZoneName: zoneName, RecordID: recordID,
			})
			logger.Info("cloudflare DNS record updated", "hostname", hostname, "target", target)

		case DNSActionConflict:
			result.Conflicts++
			result.ConflictHostnames = append(result.ConflictHostnames, hostname)
			problems = append(problems, fmt.Sprintf(
				"hostname %q already has a DNS record that Podux did not create (%s); it was left untouched",
				hostname, formatExistingRecords(plan.Existing),
			))
		}
	}

	// Remove CNAMEs we created earlier whose hostname is gone.
	for _, prev := range previous {
		if prev.RecordID == "" || prev.ZoneID == "" {
			continue
		}
		wanted := false
		for _, hostname := range desired {
			if hostname == normalizeHostname(prev.Hostname) {
				wanted = true
				break
			}
		}
		if wanted {
			continue
		}

		path := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(prev.ZoneID), url.PathEscape(prev.RecordID))
		raw, err := cfRequest(ctx, apiToken, http.MethodGet, path, nil)
		if err != nil {
			logger.Warn("cloudflare DNS cleanup: record lookup failed",
				"hostname", prev.Hostname, "recordId", prev.RecordID, "error", err)
			continue
		}
		var record DNSRecord
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &record); err != nil {
				logger.Warn("cloudflare DNS cleanup: record decode failed",
					"hostname", prev.Hostname, "error", err)
				continue
			}
		}
		if !DNSRecordDeletable(record, desired, tunnelID) {
			logger.Info("cloudflare DNS cleanup: record no longer matches the tunnel, kept",
				"hostname", prev.Hostname, "recordId", prev.RecordID)
			continue
		}
		if _, err := cfRequest(ctx, apiToken, http.MethodDelete, path, nil); err != nil {
			logger.Warn("cloudflare DNS cleanup: delete failed",
				"hostname", prev.Hostname, "recordId", prev.RecordID, "error", err)
			continue
		}
		logger.Info("cloudflare DNS record deleted", "hostname", prev.Hostname, "recordId", prev.RecordID)
	}

	result.Entries = entries
	if len(problems) > 0 {
		return result, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return result, nil
}

// isDNSRecordMissing reports whether Cloudflare rejected the lookup because the
// record no longer exists (removed outside Podux). Code 81044 is documented as
// "Record does not exist".
func isDNSRecordMissing(err error) bool {
	return err != nil && strings.Contains(err.Error(), "(code 81044)")
}

// DeleteDNSCNAMEs removes the CNAMEs this integration created, but only while
// they still point at the given tunnel. Records that now point elsewhere are
// left alone. It attempts every entry and returns an error when any lookup or
// delete fails, so the caller can keep the integration record for a retry.
func DeleteDNSCNAMEs(
	ctx context.Context,
	apiToken string,
	tunnelID string,
	entries []DNSEntry,
	logger *slog.Logger,
) (int, error) {
	if tunnelID == "" {
		return 0, fmt.Errorf("missing tunnel id")
	}
	if apiToken == "" {
		return 0, fmt.Errorf("missing api token")
	}

	deleted := 0
	problems := make([]string, 0)
	for _, entry := range entries {
		if entry.RecordID == "" || entry.ZoneID == "" {
			continue
		}
		path := fmt.Sprintf("/zones/%s/dns_records/%s",
			url.PathEscape(entry.ZoneID), url.PathEscape(entry.RecordID))

		raw, err := cfRequest(ctx, apiToken, http.MethodGet, path, nil)
		if err != nil {
			if isDNSRecordMissing(err) {
				// Already removed outside Podux: nothing left to clean up.
				logger.Info("cloudflare DNS delete: record already gone", "hostname", entry.Hostname)
				continue
			}
			problems = append(problems, fmt.Sprintf("look up DNS record %q: %v", entry.Hostname, err))
			continue
		}
		var record DNSRecord
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &record); err != nil {
				problems = append(problems, fmt.Sprintf("decode DNS record %q: %v", entry.Hostname, err))
				continue
			}
		}
		if !DNSRecordDeletable(record, nil, tunnelID) {
			logger.Info("cloudflare DNS delete: record no longer points at this tunnel, kept",
				"hostname", entry.Hostname, "recordId", entry.RecordID)
			continue
		}
		if _, err := cfRequest(ctx, apiToken, http.MethodDelete, path, nil); err != nil {
			problems = append(problems, fmt.Sprintf("delete DNS record %q: %v", entry.Hostname, err))
			continue
		}
		deleted++
		logger.Info("cloudflare DNS record deleted", "hostname", entry.Hostname, "recordId", entry.RecordID)
	}

	if len(problems) > 0 {
		return deleted, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return deleted, nil
}

func writeCNAMERecord(ctx context.Context, apiToken, method, path, hostname, target string) (DNSRecord, error) {
	raw, err := cfRequest(ctx, apiToken, method, path, map[string]any{
		"type":    "CNAME",
		"name":    hostname,
		"content": target,
		"proxied": true,
		"ttl":     1,
	})
	if err != nil {
		return DNSRecord{}, err
	}
	var record DNSRecord
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &record); err != nil {
			return DNSRecord{}, fmt.Errorf("decode DNS record: %w", err)
		}
	}
	return record, nil
}
