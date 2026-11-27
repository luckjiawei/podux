package integration

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestZoneCandidates(t *testing.T) {
	tests := []struct {
		name     string
		hostname string
		want     []string
	}{
		{
			name:     "multi level",
			hostname: "a.b.example.com",
			want:     []string{"a.b.example.com", "b.example.com", "example.com"},
		},
		{
			name:     "two labels",
			hostname: "example.com",
			want:     []string{"example.com"},
		},
		{
			name:     "deep hostname is capped at four attempts",
			hostname: "x.y.z.b.example.com",
			want:     []string{"x.y.z.b.example.com", "y.z.b.example.com", "z.b.example.com", "b.example.com"},
		},
		{
			name:     "trailing dot and case are normalised",
			hostname: "App.Example.COM.",
			want:     []string{"app.example.com", "example.com"},
		},
		{
			name:     "single label has no zone candidate",
			hostname: "localhost",
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ZoneCandidates(tt.hostname, zoneLookupAttempts)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ZoneCandidates(%q) = %#v, want %#v", tt.hostname, got, tt.want)
			}
		})
	}
}

func TestPlanDNSRecord(t *testing.T) {
	const tunnelID = "6ff42ae2-765d-4adf-8112-31c55c1551ef"
	target := tunnelID + ".cfargotunnel.com"

	t.Run("creates a missing record", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "other", Type: "CNAME", Name: "www.example.com", Content: target, Proxied: true, TTL: 1},
		})
		if plan.Action != DNSActionCreate {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionCreate)
		}
		if plan.Target != target {
			t.Fatalf("target = %q, want %q", plan.Target, target)
		}
		if plan.RecordID != "" {
			t.Fatalf("record id = %q, want empty", plan.RecordID)
		}
	})

	t.Run("noop when our proxied CNAME is already correct", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "rec1", Type: "CNAME", Name: "app.example.com", Content: target, Proxied: true, TTL: 1},
		})
		if plan.Action != DNSActionNoop {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionNoop)
		}
		if plan.RecordID != "rec1" {
			t.Fatalf("record id = %q, want rec1", plan.RecordID)
		}
	})

	t.Run("updates our CNAME when it is not proxied", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "rec1", Type: "CNAME", Name: "app.example.com", Content: target, Proxied: false, TTL: 300},
		})
		if plan.Action != DNSActionUpdate {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionUpdate)
		}
		if plan.RecordID != "rec1" {
			t.Fatalf("record id = %q, want rec1", plan.RecordID)
		}
	})

	t.Run("conflicts with an existing A record", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "a1", Type: "A", Name: "app.example.com", Content: "203.0.113.10"},
		})
		if plan.Action != DNSActionConflict {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionConflict)
		}
		if len(plan.Existing) != 1 || plan.Existing[0].ID != "a1" {
			t.Fatalf("existing = %#v, want the A record", plan.Existing)
		}
	})

	t.Run("conflicts with a CNAME pointing elsewhere", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "c1", Type: "CNAME", Name: "app.example.com", Content: "old.example.net"},
		})
		if plan.Action != DNSActionConflict {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionConflict)
		}
	})

	t.Run("conflicts when the name is shared by several records", func(t *testing.T) {
		plan := PlanDNSRecord("app.example.com", tunnelID, []DNSRecord{
			{ID: "c1", Type: "CNAME", Name: "app.example.com", Content: target, Proxied: true, TTL: 1},
			{ID: "t1", Type: "TXT", Name: "app.example.com", Content: "verification=abc"},
		})
		if plan.Action != DNSActionConflict {
			t.Fatalf("action = %q, want %q", plan.Action, DNSActionConflict)
		}
		if len(plan.Existing) != 2 {
			t.Fatalf("existing count = %d, want 2", len(plan.Existing))
		}
	})
}

func TestDNSRecordDeletable(t *testing.T) {
	const tunnelID = "tunnel123"
	target := TunnelCNAMETarget(tunnelID)

	if !DNSRecordDeletable(
		DNSRecord{Type: "CNAME", Name: "gone.example.com", Content: target},
		[]string{"app.example.com"},
		tunnelID,
	) {
		t.Fatal("expected the orphaned CNAME to be deletable")
	}

	if DNSRecordDeletable(
		DNSRecord{Type: "CNAME", Name: "gone.example.com", Content: target},
		[]string{"gone.example.com"},
		tunnelID,
	) {
		t.Fatal("a wanted hostname must not be deleted")
	}

	if DNSRecordDeletable(
		DNSRecord{Type: "CNAME", Name: "gone.example.com", Content: "elsewhere.example.net"},
		[]string{"app.example.com"},
		tunnelID,
	) {
		t.Fatal("a CNAME pointing elsewhere must not be deleted")
	}

	if DNSRecordDeletable(
		DNSRecord{Type: "A", Name: "gone.example.com", Content: target},
		[]string{"app.example.com"},
		tunnelID,
	) {
		t.Fatal("a non-CNAME record must not be deleted")
	}
}

func TestTunnelCNAMETarget(t *testing.T) {
	got := TunnelCNAMETarget(" abc-123. ")
	want := "abc-123.cfargotunnel.com"
	if got != want {
		t.Fatalf("TunnelCNAMETarget() = %q, want %q", got, want)
	}
}

func TestNormalizeHostnames(t *testing.T) {
	got := normalizeHostnames([]string{" App.Example.com ", "app.example.com.", "", "www.example.com"})
	want := []string{"app.example.com", "www.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeHostnames() = %#v, want %#v", got, want)
	}
}

func TestPlanDNSRecordConflictMessage(t *testing.T) {
	plan := PlanDNSRecord("app.example.com", "t1", []DNSRecord{
		{Type: "A", Name: "app.example.com", Content: "203.0.113.10"},
	})
	msg := formatExistingRecords(plan.Existing)
	if !strings.Contains(msg, "A app.example.com -> 203.0.113.10") {
		t.Fatalf("unexpected conflict description: %q", msg)
	}
}

// TestEnsureDNSCNAMEsAgainstStub exercises the Cloudflare calls (zone lookup,
// record listing, create, cleanup) against a local stub, so the request paths
// and payloads are covered without a real account.
func TestEnsureDNSCNAMEsAgainstStub(t *testing.T) {
	const tunnelID = "tunnel-abc"
	target := TunnelCNAMETarget(tunnelID)

	var createdBody map[string]any
	deleted := make([]string, 0)
	zoneQueries := make([]string, 0)

	writeEnvelope := func(w http.ResponseWriter, result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"errors":  []any{},
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			name := r.URL.Query().Get("name")
			zoneQueries = append(zoneQueries, name)
			if name == "example.com" {
				writeEnvelope(w, []map[string]any{{"id": "zone1", "name": "example.com"}})
				return
			}
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records":
			name := r.URL.Query().Get("name")
			if name == "taken.example.com" {
				writeEnvelope(w, []map[string]any{{
					"id": "a1", "type": "A", "name": "taken.example.com", "content": "203.0.113.10",
				}})
				return
			}
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone1/dns_records":
			raw, _ := io.ReadAll(r.Body)
			createdBody = map[string]any{}
			_ = json.Unmarshal(raw, &createdBody)
			writeEnvelope(w, map[string]any{
				"id": "rec-new", "type": "CNAME", "name": createdBody["name"],
				"content": createdBody["content"], "proxied": true, "ttl": 1,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records/old1":
			writeEnvelope(w, map[string]any{
				"id": "old1", "type": "CNAME", "name": "gone.example.com",
				"content": target, "proxied": true, "ttl": 1,
			})

		case r.Method == http.MethodDelete && r.URL.Path == "/zones/zone1/dns_records/old1":
			deleted = append(deleted, "old1")
			writeEnvelope(w, map[string]any{"id": "old1"})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	result, err := EnsureDNSCNAMEs(
		context.Background(),
		"fake-token",
		[]string{"a.b.example.com", "taken.example.com"},
		tunnelID,
		[]DNSEntry{{Hostname: "gone.example.com", ZoneID: "zone1", ZoneName: "example.com", RecordID: "old1"}},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	if len(result.Entries) != 1 || result.Entries[0].Hostname != "a.b.example.com" || result.Entries[0].RecordID != "rec-new" {
		t.Fatalf("entries = %#v, want the created a.b.example.com record", result.Entries)
	}
	if result.Created != 1 || result.Conflicts != 1 || result.Errors != 0 || result.Noop != 0 || result.Updated != 0 {
		t.Fatalf("counts = %#v, want created 1 / conflicts 1", result)
	}
	if len(result.ConflictHostnames) != 1 || result.ConflictHostnames[0] != "taken.example.com" {
		t.Fatalf("conflict hostnames = %#v", result.ConflictHostnames)
	}
	if createdBody["name"] != "a.b.example.com" || createdBody["content"] != target {
		t.Fatalf("created record = %#v", createdBody)
	}
	if createdBody["proxied"] != true || createdBody["ttl"] != float64(1) {
		t.Fatalf("created record flags = %#v, want proxied + ttl 1", createdBody)
	}
	if !reflect.DeepEqual(zoneQueries, []string{"a.b.example.com", "b.example.com", "example.com", "taken.example.com", "example.com"}) {
		t.Fatalf("zone lookup order = %#v", zoneQueries)
	}
	if len(deleted) != 1 || deleted[0] != "old1" {
		t.Fatalf("deleted = %#v, want the stale record", deleted)
	}
	if err == nil || !strings.Contains(err.Error(), "taken.example.com") || !strings.Contains(err.Error(), "left untouched") {
		t.Fatalf("error = %v, want a readable conflict for taken.example.com", err)
	}
}

// TestEnsureDNSCNAMEsCounts covers the counters returned to the sync-dns UI:
// every hostname must land in exactly one of created/updated/noop/conflicts.
func TestEnsureDNSCNAMEsCounts(t *testing.T) {
	const tunnelID = "tunnel-counts"
	target := TunnelCNAMETarget(tunnelID)

	writeEnvelope := func(w http.ResponseWriter, result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"errors":  []any{},
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			if r.URL.Query().Get("name") == "example.com" {
				writeEnvelope(w, []map[string]any{{"id": "zone1", "name": "example.com"}})
				return
			}
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records":
			switch r.URL.Query().Get("name") {
			case "noop.example.com":
				writeEnvelope(w, []map[string]any{{
					"id": "n1", "type": "CNAME", "name": "noop.example.com",
					"content": target, "proxied": true, "ttl": 1,
				}})
			case "update.example.com":
				writeEnvelope(w, []map[string]any{{
					"id": "u1", "type": "CNAME", "name": "update.example.com",
					"content": target, "proxied": false, "ttl": 300,
				}})
			case "conflict.example.com":
				writeEnvelope(w, []map[string]any{{
					"id": "c1", "type": "A", "name": "conflict.example.com",
					"content": "203.0.113.20",
				}})
			default:
				writeEnvelope(w, []map[string]any{})
			}

		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone1/dns_records":
			writeEnvelope(w, map[string]any{"id": "created-1", "type": "CNAME"})

		case r.Method == http.MethodPut && r.URL.Path == "/zones/zone1/dns_records/u1":
			writeEnvelope(w, map[string]any{"id": "u1", "type": "CNAME"})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	result, err := EnsureDNSCNAMEs(
		context.Background(),
		"fake-token",
		[]string{"create.example.com", "noop.example.com", "update.example.com", "conflict.example.com"},
		tunnelID,
		nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	if result.Created != 1 || result.Updated != 1 || result.Noop != 1 || result.Conflicts != 1 || result.Errors != 0 {
		t.Fatalf("counts = created %d / updated %d / noop %d / conflicts %d / errors %d, want 1/1/1/1/0",
			result.Created, result.Updated, result.Noop, result.Conflicts, result.Errors)
	}
	if len(result.ConflictHostnames) != 1 || result.ConflictHostnames[0] != "conflict.example.com" {
		t.Fatalf("conflict hostnames = %#v", result.ConflictHostnames)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %#v, want the three managed hostnames", result.Entries)
	}
	if err == nil || !strings.Contains(err.Error(), "conflict.example.com") {
		t.Fatalf("err = %v, want the conflict to be reported", err)
	}
}

// TestDeleteDNSCNAMEsAgainstStub covers the delete path: only CNAMEs still
// pointing at this tunnel are removed, and lookup failures are reported.
func TestDeleteDNSCNAMEsAgainstStub(t *testing.T) {
	const tunnelID = "tunnel-delete"
	target := TunnelCNAMETarget(tunnelID)

	deletedPaths := make([]string, 0)

	writeEnvelope := func(w http.ResponseWriter, result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"errors":  []any{},
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records/ours":
			writeEnvelope(w, map[string]any{
				"id": "ours", "type": "CNAME", "name": "ours.example.com",
				"content": target, "proxied": true, "ttl": 1,
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/zones/zone1/dns_records/ours":
			deletedPaths = append(deletedPaths, r.URL.Path)
			writeEnvelope(w, map[string]any{"id": "ours"})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records/foreign":
			writeEnvelope(w, map[string]any{
				"id": "foreign", "type": "CNAME", "name": "foreign.example.com",
				"content": "other-tunnel.cfargotunnel.com", "proxied": true, "ttl": 1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records/missing":
			// Removed outside Podux: treated as already cleaned up.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"errors":  []map[string]any{{"code": 81044, "message": "Record does not exist."}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone1/dns_records/broken":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"errors":  []map[string]any{{"code": 10000, "message": "Internal error."}},
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	deleted, err := DeleteDNSCNAMEs(
		context.Background(),
		"fake-token",
		tunnelID,
		[]DNSEntry{
			{Hostname: "ours.example.com", ZoneID: "zone1", RecordID: "ours"},
			{Hostname: "foreign.example.com", ZoneID: "zone1", RecordID: "foreign"},
			{Hostname: "missing.example.com", ZoneID: "zone1", RecordID: "missing"},
			{Hostname: "broken.example.com", ZoneID: "zone1", RecordID: "broken"},
		},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if len(deletedPaths) != 1 || deletedPaths[0] != "/zones/zone1/dns_records/ours" {
		t.Fatalf("deleted paths = %#v, want only the record pointing at this tunnel", deletedPaths)
	}
	if err == nil || !strings.Contains(err.Error(), "broken.example.com") {
		t.Fatalf("err = %v, want the failed lookup to be reported", err)
	}
	if strings.Contains(err.Error(), "missing.example.com") {
		t.Fatalf("err = %v, a record removed outside Podux must not abort the cleanup", err)
	}
}

// TestWithAccountsKeepsDNSEntries guards the metadata contract: validating an
// integration must not wipe the tunnel/DNS entries that delete and sync rely on.
func TestWithAccountsKeepsDNSEntries(t *testing.T) {
	raw := map[string]any{
		"tunnel": map[string]any{"id": "tun-1", "name": "podux"},
		"dns":    []any{map[string]any{"hostname": "app.example.com", "recordId": "r1"}},
	}

	meta := WithAccounts(raw, []CloudflareAccount{{ID: "acc1", Name: "Test"}})

	if _, ok := meta["tunnel"]; !ok {
		t.Fatalf("tunnel entry was dropped: %#v", meta)
	}
	if dns, ok := meta["dns"].([]any); !ok || len(dns) != 1 {
		t.Fatalf("dns entries were dropped: %#v", meta["dns"])
	}
	accounts, ok := meta["accounts"].([]CloudflareAccount)
	if !ok || len(accounts) != 1 || accounts[0].ID != "acc1" {
		t.Fatalf("accounts = %#v", meta["accounts"])
	}
}
