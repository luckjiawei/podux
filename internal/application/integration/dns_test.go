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

	entries, err := EnsureDNSCNAMEs(
		context.Background(),
		"fake-token",
		[]string{"a.b.example.com", "taken.example.com"},
		tunnelID,
		[]DNSEntry{{Hostname: "gone.example.com", ZoneID: "zone1", ZoneName: "example.com", RecordID: "old1"}},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	if len(entries) != 1 || entries[0].Hostname != "a.b.example.com" || entries[0].RecordID != "rec-new" {
		t.Fatalf("entries = %#v, want the created a.b.example.com record", entries)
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
