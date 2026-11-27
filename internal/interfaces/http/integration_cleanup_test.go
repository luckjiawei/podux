package httphandler

import (
	"context"
	"errors"
	"testing"
	"time"

	"podux/internal/application/integration"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	_ "podux/migrations"
)

// newTestApp returns a fresh PocketBase app with the Podux migrations applied.
func newTestApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

// createIntegration inserts an fh_integrations record with a matching
// th_tunnels row, mirroring what a real Cloudflare integration looks like.
func createIntegration(t *testing.T, app *tests.TestApp, status string) *core.Record {
	t.Helper()

	collection, err := app.FindCollectionByNameOrId("fh_integrations")
	if err != nil {
		t.Fatalf("find fh_integrations: %v", err)
	}
	record := core.NewRecord(collection)
	record.Set("name", "test integration")
	record.Set("integrationsType", "cloudflare")
	record.Set("credentials", "fake-token-1234")
	record.Set("status", status)
	record.Set("metadata", map[string]any{
		"accounts": []any{map[string]any{"id": "acc-1", "name": "Account"}},
		"tunnel":   map[string]any{"id": "tun-1", "name": "podux", "token": "tunnel-token"},
	})
	if err := app.Save(record); err != nil {
		t.Fatalf("save integration: %v", err)
	}

	tunnelCollection, err := app.FindCollectionByNameOrId("th_tunnels")
	if err != nil {
		t.Fatalf("find th_tunnels: %v", err)
	}
	tunnel := core.NewRecord(tunnelCollection)
	tunnel.Set("integrationId", record.Id)
	tunnel.Set("type", "cloudflare")
	if err := app.Save(tunnel); err != nil {
		t.Fatalf("save tunnel: %v", err)
	}

	return record
}

func readStatus(t *testing.T, app *tests.TestApp, id string) string {
	t.Helper()
	record, err := app.FindRecordById("fh_integrations", id)
	if err != nil {
		t.Fatalf("find integration %s: %v", id, err)
	}
	return record.GetString("status")
}

func integrationGone(app *tests.TestApp, id string) bool {
	_, err := app.FindRecordById("fh_integrations", id)
	return err != nil
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before the timeout")
}

// TestBackgroundCleanupDoesNotBlockResponse locks the async contract: starting
// the cleanup returns immediately, the record stays while cleanup is blocked,
// and it is deleted once the tunnel removal finishes.
func TestBackgroundCleanupDoesNotBlockResponse(t *testing.T) {
	app := newTestApp(t)
	record := createIntegration(t, app, integration.StatusDeleting)

	entered := make(chan struct{})
	release := make(chan struct{})
	handler := &IntegrationHandler{
		app: app,
		deleteTunnel: func(_ context.Context, _ string) error {
			close(entered)
			<-release
			return nil
		},
	}

	// Must return before the cleanup function finishes.
	handler.runCleanupInBackground(record.Id, discardLogger())

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("background cleanup never started")
	}

	// Cleanup is still blocked: the record must still exist.
	if integrationGone(app, record.Id) {
		t.Fatal("record was deleted before the tunnel cleanup finished")
	}
	if status := readStatus(t, app, record.Id); status != integration.StatusDeleting {
		t.Fatalf("status = %q, want deleting", status)
	}

	close(release)
	waitFor(t, 2*time.Second, func() bool { return integrationGone(app, record.Id) })

	rows, err := app.FindRecordsByFilter(
		"th_tunnels", `integrationId = {:id}`, "", 0, 0, map[string]any{"id": record.Id},
	)
	if err != nil {
		t.Fatalf("list tunnels: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("th_tunnels rows = %d, want 0", len(rows))
	}
}

// TestCleanupFailureKeepsRecordForRetry locks the recovery contract: when the
// tunnel removal keeps failing, the record is kept with status cleanup_failed,
// and a retry deletes it once the tunnel removal succeeds.
func TestCleanupFailureKeepsRecordForRetry(t *testing.T) {
	app := newTestApp(t)
	record := createIntegration(t, app, integration.StatusDeleting)

	tunnelErr := errors.New("cloudflare: This tunnel has active connections (code 1013)")
	handler := &IntegrationHandler{
		app: app,
		deleteTunnel: func(_ context.Context, _ string) error {
			return tunnelErr
		},
	}

	handler.runCleanupInBackground(record.Id, discardLogger())
	waitFor(t, 2*time.Second, func() bool {
		return readStatus(t, app, record.Id) == integration.StatusCleanupFailed
	})

	// The record and its tunnel row survive so the cleanup can be retried.
	rows, err := app.FindRecordsByFilter(
		"th_tunnels", `integrationId = {:id}`, "", 0, 0, map[string]any{"id": record.Id},
	)
	if err != nil {
		t.Fatalf("list tunnels: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("th_tunnels rows = %d, want 1 (kept for retry)", len(rows))
	}
	if got := readStatus(t, app, record.Id); got != integration.StatusCleanupFailed {
		t.Fatalf("status = %q, want cleanup_failed", got)
	}

	// Now the tunnel is free: the retry removes the tunnel row and the record.
	handler.deleteTunnel = func(_ context.Context, _ string) error { return nil }
	code, body := handler.retryCleanup(record.Id)
	if code != 200 {
		t.Fatalf("retry code = %d, body = %v, want 200", code, body)
	}
	if !integrationGone(app, record.Id) {
		t.Fatal("record still exists after a successful retry")
	}
	rows, err = app.FindRecordsByFilter(
		"th_tunnels", `integrationId = {:id}`, "", 0, 0, map[string]any{"id": record.Id},
	)
	if err != nil {
		t.Fatalf("list tunnels: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("th_tunnels rows = %d, want 0", len(rows))
	}
}

// TestRetryCleanupStatusGate locks the retry preconditions: only a
// cleanup_failed record can be retried, and a missing record is a 404.
func TestRetryCleanupStatusGate(t *testing.T) {
	app := newTestApp(t)
	handler := &IntegrationHandler{
		app:          app,
		deleteTunnel: func(_ context.Context, _ string) error { return nil },
	}

	if code, _ := handler.retryCleanup("doesnotexist123"); code != 404 {
		t.Fatalf("missing record code = %d, want 404", code)
	}

	for _, status := range []string{
		integration.StatusActive,
		integration.StatusInvalid,
		integration.StatusExpired,
		integration.StatusDeleting,
	} {
		record := createIntegration(t, app, status)
		code, body := handler.retryCleanup(record.Id)
		if code != 409 {
			t.Fatalf("status %q: code = %d, want 409", status, code)
		}
		if body["status"] != status {
			t.Fatalf("status %q: body status = %v", status, body["status"])
		}
		if got := readStatus(t, app, record.Id); got != status {
			t.Fatalf("status %q was changed to %q by a rejected retry", status, got)
		}
	}
}
