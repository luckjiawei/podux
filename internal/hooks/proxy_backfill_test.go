package hooks

import (
	"context"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	_ "podux/migrations"
)

func newHookTestApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

func saveRecord(t *testing.T, app *tests.TestApp, collection string, values map[string]any) *core.Record {
	t.Helper()
	coll, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatalf("find %s: %v", collection, err)
	}
	record := core.NewRecord(coll)
	for key, value := range values {
		record.Set(key, value)
	}
	if err := app.Save(record); err != nil {
		t.Fatalf("save %s: %v", collection, err)
	}
	return record
}

func saveTunnel(t *testing.T, app *tests.TestApp, tunnelType string, integrationID string) *core.Record {
	t.Helper()
	values := map[string]any{"type": tunnelType}
	if integrationID != "" {
		values["integrationId"] = integrationID
	}
	return saveRecord(t, app, "th_tunnels", values)
}

func saveProxy(t *testing.T, app *tests.TestApp, tunnelID string, proxyType string) *core.Record {
	t.Helper()
	values := map[string]any{
		"name":       "backfill proxy",
		"proxyType":  "http",
		"localIP":    "127.0.0.1",
		"localPort":  "8080",
		"status":     "enabled",
		"bootStatus": "offline",
		"tunnelId":   tunnelID,
	}
	if proxyType != "" {
		values["type"] = proxyType
	}
	return saveRecord(t, app, "fh_proxies", values)
}

// TestBackfillProxyTypesRepairsAndSyncs covers the legacy rows written before
// the form sent type: a cloudflare proxy gets type=cloudflare and its
// integration is synced exactly once, while a second run is a no-op.
func TestBackfillProxyTypesRepairsAndSyncs(t *testing.T) {
	app := newHookTestApp(t)

	integrationRecord := saveRecord(t, app, "fh_integrations", map[string]any{
		"name":             "backfill integration",
		"integrationsType": "cloudflare",
		"credentials":      "fake-token-1234",
		"status":           "active",
	})
	tunnel := saveTunnel(t, app, "cloudflare", integrationRecord.Id)
	proxy := saveProxy(t, app, tunnel.Id, "")

	var synced []string
	sync := func(_ context.Context, integrationID string) error {
		synced = append(synced, integrationID)
		return nil
	}

	// Repairs two rows of the same integration but syncs it only once.
	second := saveProxy(t, app, tunnel.Id, "frp")

	if repaired := backfillProxyTypes(app, sync); repaired != 2 {
		t.Fatalf("repaired = %d, want 2", repaired)
	}
	if len(synced) != 1 || synced[0] != integrationRecord.Id {
		t.Fatalf("synced = %#v, want one call for %s", synced, integrationRecord.Id)
	}

	for _, record := range []*core.Record{proxy, second} {
		reloaded, err := app.FindRecordById("fh_proxies", record.Id)
		if err != nil {
			t.Fatalf("reload proxy: %v", err)
		}
		if got := reloaded.GetString("type"); got != "cloudflare" {
			t.Fatalf("proxy %s type = %q, want cloudflare", record.Id, got)
		}
	}

	// Idempotent: nothing left to repair, so no extra sync.
	if repaired := backfillProxyTypes(app, sync); repaired != 0 {
		t.Fatalf("second repaired = %d, want 0", repaired)
	}
	if len(synced) != 1 {
		t.Fatalf("synced after second run = %#v, want still one call", synced)
	}
}

// TestBackfillProxyTypesFillsFrp verifies the frp branch: no cloudflare sync is
// triggered for frp tunnels.
func TestBackfillProxyTypesFillsFrp(t *testing.T) {
	app := newHookTestApp(t)
	tunnel := saveTunnel(t, app, "frp", "")
	proxy := saveProxy(t, app, tunnel.Id, "")

	called := false
	if repaired := backfillProxyTypes(app, func(context.Context, string) error {
		called = true
		return nil
	}); repaired != 1 {
		t.Fatalf("repaired = %d, want 1", repaired)
	}
	if called {
		t.Fatal("frp backfill must not trigger a cloudflare sync")
	}

	reloaded, err := app.FindRecordById("fh_proxies", proxy.Id)
	if err != nil {
		t.Fatalf("reload proxy: %v", err)
	}
	if got := reloaded.GetString("type"); got != "frp" {
		t.Fatalf("type = %q, want frp", got)
	}
}
