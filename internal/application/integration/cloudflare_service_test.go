package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestWithAccountsHandlesEmptyMetadata covers the P0: metadata can be nil, a
// JSON null, or a typed nil map, and none of those may leave the result nil.
func TestWithAccountsHandlesEmptyMetadata(t *testing.T) {
	cases := []struct {
		name string
		raw  any
	}{
		{"nil", nil},
		{"json null", json.RawMessage("null")},
		{"typed nil map", map[string]any(nil)},
	}

	accounts := []CloudflareAccount{{ID: "acc1", Name: "Test Account"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta := WithAccounts(tc.raw, accounts)
			if meta == nil {
				t.Fatal("WithAccounts returned a nil map")
			}
			got, ok := meta["accounts"].([]CloudflareAccount)
			if !ok || len(got) != 1 || got[0].ID != "acc1" {
				t.Fatalf("accounts = %#v", meta["accounts"])
			}
		})
	}
}

// TestDeleteTunnelAgainstStub checks the request shape of the tunnel delete.
func TestDeleteTunnelAgainstStub(t *testing.T) {
	var gotMethod, gotPath string

	writeEnvelope := func(w http.ResponseWriter, success bool, result any, errs []map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": success,
			"errors":  errs,
			"result":  result,
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		writeEnvelope(w, true, nil, []map[string]any{})
	}))
	defer srv.Close()

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	defer func() { cloudflareAPIBase = oldBase }()

	if err := DeleteTunnel(context.Background(), "fake-token", "acc1", "tun1"); err != nil {
		t.Fatalf("DeleteTunnel err = %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/accounts/acc1/cfd_tunnel/tun1" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
}

// TestDeleteTunnelWithRetry covers the "active connections" retry policy with a
// fake delete function so no real API or long delay is involved.
func TestDeleteTunnelWithRetry(t *testing.T) {
	activeErr := errors.New(`cloudflare: This tunnel has active connections. Please stop all cloudflared replicas, or wait a few minutes (code 1013)`)

	t.Run("succeeds after active-connection retries", func(t *testing.T) {
		var calls int32
		err := deleteTunnelWithRetry(context.Background(), "tun1", quietLogger(), 5, time.Millisecond, func() error {
			if atomic.AddInt32(&calls, 1) < 3 {
				return activeErr
			}
			return nil
		})
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if got := atomic.LoadInt32(&calls); got != 3 {
			t.Fatalf("calls = %d, want 3", got)
		}
	})

	t.Run("does not retry a permanent error", func(t *testing.T) {
		var calls int32
		authErr := errors.New("cloudflare: Invalid request headers (code 6003)")
		err := deleteTunnelWithRetry(context.Background(), "tun1", quietLogger(), 5, time.Millisecond, func() error {
			atomic.AddInt32(&calls, 1)
			return authErr
		})
		if !errors.Is(err, authErr) {
			t.Fatalf("err = %v, want %v", err, authErr)
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("calls = %d, want 1 (no retry for a permanent error)", got)
		}
	})

	t.Run("stops after the attempt budget", func(t *testing.T) {
		var calls int32
		err := deleteTunnelWithRetry(context.Background(), "tun1", quietLogger(), 3, time.Millisecond, func() error {
			atomic.AddInt32(&calls, 1)
			return activeErr
		})
		if err == nil || !strings.Contains(err.Error(), "after 3 attempts") {
			t.Fatalf("err = %v, want the attempt budget in the message", err)
		}
		if got := atomic.LoadInt32(&calls); got != 3 {
			t.Fatalf("calls = %d, want 3", got)
		}
	})

	t.Run("honours context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var calls int32
		err := deleteTunnelWithRetry(ctx, "tun1", quietLogger(), 5, time.Hour, func() error {
			if atomic.AddInt32(&calls, 1) == 1 {
				cancel()
			}
			return activeErr
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("calls = %d, want 1", got)
		}
	})
}

// TestMaskTokenFormat locks the log redaction format: at most eight characters
// and never the token prefix.
func TestMaskTokenFormat(t *testing.T) {
	cases := []struct {
		name  string
		token string
		want  string
	}{
		{"empty", "", "••••"},
		{"short", "abc", "••••"},
		{"four", "abcd", "••••"},
		{"five", "abcde", "••••bcde"},
		{"normal", "abcdefghijklmnop82cc", "••••82cc"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := maskToken(tc.token)
			if got != tc.want {
				t.Fatalf("maskToken(%q) = %q, want %q", tc.token, got, tc.want)
			}
			if len([]rune(got)) > 8 {
				t.Fatalf("maskToken(%q) = %q, longer than 8 characters", tc.token, got)
			}
			if len(tc.token) > 4 && strings.Contains(got, tc.token[:4]) {
				t.Fatalf("maskToken(%q) = %q leaks the token prefix", tc.token, got)
			}
		})
	}
}

// TestDeleteTunnelWithRetryTreatsMissingTunnelAsDone keeps a retried cleanup
// idempotent: a tunnel that is already gone must not fail the cleanup.
func TestDeleteTunnelWithRetryTreatsMissingTunnelAsDone(t *testing.T) {
	var calls int32
	err := deleteTunnelWithRetry(context.Background(), "tun1", quietLogger(), 5, time.Millisecond, func() error {
		atomic.AddInt32(&calls, 1)
		return errors.New("cloudflare: tunnel not found (code 1003)")
	})
	if err != nil {
		t.Fatalf("err = %v, want nil for an already deleted tunnel", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}
