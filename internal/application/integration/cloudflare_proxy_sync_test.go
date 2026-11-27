package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	_ "podux/migrations"
)

func newIntegrationTestApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

// seedCloudflareProxy creates an integration + cloudflare tunnel + enabled proxy
// the same way the UI does: the proxy only carries tunnelId, never fh_proxies.type.
func seedCloudflareProxy(t *testing.T, app *tests.TestApp) (*core.Record, *core.Record) {
	t.Helper()

	integrationCollection, err := app.FindCollectionByNameOrId("fh_integrations")
	if err != nil {
		t.Fatalf("find fh_integrations: %v", err)
	}
	integrationRecord := core.NewRecord(integrationCollection)
	integrationRecord.Set("name", "UI integration")
	integrationRecord.Set("integrationsType", "cloudflare")
	integrationRecord.Set("credentials", "fake-token-1234")
	integrationRecord.Set("status", "active")
	integrationRecord.Set("metadata", map[string]any{
		"accounts": []any{map[string]any{"id": "acc-1", "name": "Account"}},
		"tunnel":   map[string]any{"id": "tun-1", "name": "podux", "token": "tunnel-token"},
	})
	if err := app.Save(integrationRecord); err != nil {
		t.Fatalf("save integration: %v", err)
	}

	tunnelCollection, err := app.FindCollectionByNameOrId("th_tunnels")
	if err != nil {
		t.Fatalf("find th_tunnels: %v", err)
	}
	tunnelRecord := core.NewRecord(tunnelCollection)
	tunnelRecord.Set("integrationId", integrationRecord.Id)
	tunnelRecord.Set("type", "cloudflare")
	if err := app.Save(tunnelRecord); err != nil {
		t.Fatalf("save tunnel: %v", err)
	}

	proxyCollection, err := app.FindCollectionByNameOrId("fh_proxies")
	if err != nil {
		t.Fatalf("find fh_proxies: %v", err)
	}
	proxyRecord := core.NewRecord(proxyCollection)
	proxyRecord.Set("name", "test.podux.io")
	proxyRecord.Set("proxyType", "http")
	proxyRecord.Set("localIP", "127.0.0.1")
	proxyRecord.Set("localPort", "8080")
	proxyRecord.Set("customDomains", []string{"test.podux.io"})
	proxyRecord.Set("status", "enabled")
	proxyRecord.Set("bootStatus", "offline")
	proxyRecord.Set("tunnelId", tunnelRecord.Id)
	// Deliberately no type: this is what the UI used to write.
	if err := app.Save(proxyRecord); err != nil {
		t.Fatalf("save proxy: %v", err)
	}

	return integrationRecord, tunnelRecord
}

// TestCollectCloudflareProxiesIgnoresProxyType is the regression for the root
// cause: a UI-created proxy has only tunnelId and must still be collected.
func TestCollectCloudflareProxiesIgnoresProxyType(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	service := NewCloudflareService(app)
	proxies, err := service.collectCloudflareProxies(integrationRecord.Id)
	if err != nil {
		t.Fatalf("collectCloudflareProxies err = %v", err)
	}
	if len(proxies) != 1 {
		t.Fatalf("collected %d proxies, want 1 (type is empty on purpose)", len(proxies))
	}
	if got := recordStringSlice(proxies[0], "customDomains"); len(got) != 1 || got[0] != "test.podux.io" {
		t.Fatalf("proxy customDomains = %#v, want [test.podux.io]", got)
	}

	// status is still required: a disabled proxy must not be collected.
	proxies[0].Set("status", "disabled")
	if err := app.Save(proxies[0]); err != nil {
		t.Fatalf("disable proxy: %v", err)
	}
	proxies, err = service.collectCloudflareProxies(integrationRecord.Id)
	if err != nil {
		t.Fatalf("collectCloudflareProxies after disable err = %v", err)
	}
	if len(proxies) != 0 {
		t.Fatalf("collected %d disabled proxies, want 0", len(proxies))
	}
}

// TestSyncTunnelForProxyPushesRoutesAndDNS covers the whole UI chain: an
// ensure-tunnel row plus a proxy with no type must produce at least one ingress
// route, and that hostname must reach EnsureDNSCNAMEs.
func TestSyncTunnelForProxyPushesRoutesAndDNS(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	var (
		mu           sync.Mutex
		routeCount   int
		routeHosts   []string
		dnsCreated   []string
		zoneQueries  []string
		configCalled bool
	)

	writeEnvelope := func(w http.ResponseWriter, result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"errors":  []map[string]any{},
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/accounts/acc-1/cfd_tunnel/tun-1/configurations":
			var payload struct {
				Config struct {
					Ingress []struct {
						Hostname string `json:"hostname"`
						Service  string `json:"service"`
					} `json:"ingress"`
				} `json:"config"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode ingress config: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			configCalled = true
			routeHosts = routeHosts[:0]
			for _, entry := range payload.Config.Ingress {
				if entry.Hostname != "" {
					routeHosts = append(routeHosts, entry.Hostname)
				}
			}
			routeCount = len(routeHosts)
			writeEnvelope(w, map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			zoneQueries = append(zoneQueries, r.URL.Query().Get("name"))
			if r.URL.Query().Get("name") == "podux.io" {
				writeEnvelope(w, []map[string]any{{"id": "zone-1", "name": "podux.io"}})
				return
			}
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-1/dns_records":
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-1/dns_records":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode dns body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			name, _ := body["name"].(string)
			dnsCreated = append(dnsCreated, name)
			writeEnvelope(w, map[string]any{"id": "rec-1", "name": name})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	service := NewCloudflareService(app)
	if err := service.SyncTunnelForProxy(context.Background(), integrationRecord.Id); err != nil {
		t.Fatalf("SyncTunnelForProxy err = %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if !configCalled {
		t.Fatal("SyncIngress never pushed a tunnel configuration")
	}
	if routeCount < 1 {
		t.Fatalf("routeCount = %d, want >= 1", routeCount)
	}
	if len(routeHosts) != 1 || routeHosts[0] != "test.podux.io" {
		t.Fatalf("ingress hostnames = %#v, want [test.podux.io]", routeHosts)
	}
	if len(dnsCreated) != 1 || dnsCreated[0] != "test.podux.io" {
		t.Fatalf("DNS created = %#v, want [test.podux.io]", dnsCreated)
	}
	if len(zoneQueries) == 0 {
		t.Fatal("EnsureDNSCNAMEs did not look up a zone")
	}
}

// TestSyncTunnelForProxyServiceSchemeFollowsProxyType pins the ingress service
// scheme to proxyType: an https backend must not be downgraded to http, and a
// legacy tcp cloudflare row falls back to http.
func TestSyncTunnelForProxyServiceSchemeFollowsProxyType(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, tunnel := seedCloudflareProxy(t, app)

	// The seeded proxy becomes the https backend.
	httpsProxy, err := app.FindFirstRecordByFilter(
		"fh_proxies", `tunnelId = {:tunnelId}`, map[string]any{"tunnelId": tunnel.Id},
	)
	if err != nil {
		t.Fatalf("find seeded proxy: %v", err)
	}
	httpsProxy.Set("proxyType", "https")
	if err := app.Save(httpsProxy); err != nil {
		t.Fatalf("set https proxyType: %v", err)
	}

	// A second proxy keeps the legacy tcp value to prove the http fallback.
	proxyCollection, err := app.FindCollectionByNameOrId("fh_proxies")
	if err != nil {
		t.Fatalf("find fh_proxies: %v", err)
	}
	plainProxy := core.NewRecord(proxyCollection)
	plainProxy.Set("name", "plain.podux.io")
	plainProxy.Set("proxyType", "tcp")
	plainProxy.Set("localIP", "127.0.0.1")
	plainProxy.Set("localPort", "8080")
	plainProxy.Set("customDomains", []string{"plain.podux.io"})
	plainProxy.Set("status", "enabled")
	plainProxy.Set("bootStatus", "offline")
	plainProxy.Set("tunnelId", tunnel.Id)
	if err := app.Save(plainProxy); err != nil {
		t.Fatalf("save second proxy: %v", err)
	}

	var (
		mu       sync.Mutex
		services = map[string]string{}
	)

	writeEnvelope := func(w http.ResponseWriter, result any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"errors":  []map[string]any{},
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/accounts/acc-1/cfd_tunnel/tun-1/configurations":
			var payload struct {
				Config struct {
					Ingress []struct {
						Hostname string `json:"hostname"`
						Service  string `json:"service"`
					} `json:"ingress"`
				} `json:"config"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode ingress config: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, entry := range payload.Config.Ingress {
				if entry.Hostname != "" {
					services[entry.Hostname] = entry.Service
				}
			}
			writeEnvelope(w, map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			if r.URL.Query().Get("name") == "podux.io" {
				writeEnvelope(w, []map[string]any{{"id": "zone-1", "name": "podux.io"}})
				return
			}
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-1/dns_records":
			writeEnvelope(w, []map[string]any{})

		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-1/dns_records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			name, _ := body["name"].(string)
			writeEnvelope(w, map[string]any{"id": "rec-" + name, "name": name})

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	service := NewCloudflareService(app)
	if err := service.SyncTunnelForProxy(context.Background(), integrationRecord.Id); err != nil {
		t.Fatalf("SyncTunnelForProxy err = %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if got := services["test.podux.io"]; got != "https://127.0.0.1:8080" {
		t.Fatalf("https proxy service = %q, want https://127.0.0.1:8080", got)
	}
	if got := services["plain.podux.io"]; got != "http://127.0.0.1:8080" {
		t.Fatalf("legacy tcp proxy service = %q, want http://127.0.0.1:8080", got)
	}
}
