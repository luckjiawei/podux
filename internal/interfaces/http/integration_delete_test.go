package httphandler

import (
	"bytes"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

// TestRunIntegrationTeardownOrder locks the delete contract: cloudflared is
// stopped first, then DNS is cleaned up, then the Cloudflare tunnel is removed,
// and the record is deleted last.
func TestRunIntegrationTeardownOrder(t *testing.T) {
	steps := make([]string, 0, 4)

	err := runIntegrationTeardown(
		discardLogger(),
		func() error {
			steps = append(steps, "terminate")
			return nil
		},
		func() (int, error) {
			steps = append(steps, "dns")
			return 2, nil
		},
		func() error {
			steps = append(steps, "tunnel")
			return nil
		},
		func() error {
			steps = append(steps, "record")
			return nil
		},
	)

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !reflect.DeepEqual(steps, []string{"terminate", "dns", "tunnel", "record"}) {
		t.Fatalf("steps = %#v, want terminate -> dns -> tunnel -> record", steps)
	}
}

// TestRunIntegrationTeardownStopsAtFailure makes sure a failed stop or DNS
// cleanup aborts the chain, so a broken cleanup never deletes the record.
func TestRunIntegrationTeardownStopsAtFailure(t *testing.T) {
	stopErr := errors.New("stop failed")
	dnsErr := errors.New("dns failed")

	t.Run("stop failure", func(t *testing.T) {
		steps := make([]string, 0, 4)
		err := runIntegrationTeardown(
			discardLogger(),
			func() error { steps = append(steps, "terminate"); return stopErr },
			func() (int, error) { steps = append(steps, "dns"); return 0, nil },
			func() error { steps = append(steps, "tunnel"); return nil },
			func() error { steps = append(steps, "record"); return nil },
		)
		if !errors.Is(err, stopErr) {
			t.Fatalf("err = %v, want %v", err, stopErr)
		}
		if !reflect.DeepEqual(steps, []string{"terminate"}) {
			t.Fatalf("steps = %#v, want only terminate", steps)
		}
	})

	t.Run("dns failure", func(t *testing.T) {
		steps := make([]string, 0, 4)
		err := runIntegrationTeardown(
			discardLogger(),
			func() error { steps = append(steps, "terminate"); return nil },
			func() (int, error) { steps = append(steps, "dns"); return 1, dnsErr },
			func() error { steps = append(steps, "tunnel"); return nil },
			func() error { steps = append(steps, "record"); return nil },
		)
		if !errors.Is(err, dnsErr) {
			t.Fatalf("err = %v, want %v", err, dnsErr)
		}
		if !reflect.DeepEqual(steps, []string{"terminate", "dns"}) {
			t.Fatalf("steps = %#v, want terminate then dns only", steps)
		}
	})
}

// TestRunIntegrationTeardownTunnelFailureStillDeletes locks the "don't block"
// rule: when Cloudflare still refuses to delete the tunnel, the failure is
// logged with step=tunnel and the record is still removed.
func TestRunIntegrationTeardownTunnelFailureStillDeletes(t *testing.T) {
	tunnelErr := errors.New("This tunnel has active connections")
	steps := make([]string, 0, 4)
	var logBuf bytes.Buffer

	err := runIntegrationTeardown(
		slog.New(slog.NewTextHandler(&logBuf, nil)),
		func() error { steps = append(steps, "terminate"); return nil },
		func() (int, error) { steps = append(steps, "dns"); return 0, nil },
		func() error { steps = append(steps, "tunnel"); return tunnelErr },
		func() error { steps = append(steps, "record"); return nil },
	)

	if err != nil {
		t.Fatalf("err = %v, want nil (tunnel failure must not block deletion)", err)
	}
	if !reflect.DeepEqual(steps, []string{"terminate", "dns", "tunnel", "record"}) {
		t.Fatalf("steps = %#v, want the record step to still run", steps)
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "tunnel cleanup failed") {
		t.Fatalf("log = %q, want a tunnel cleanup error", logged)
	}
	if !strings.Contains(logged, "step=tunnel") {
		t.Fatalf("log = %q, want step=tunnel", logged)
	}
	if !strings.Contains(logged, "active connections") {
		t.Fatalf("log = %q, want the underlying error", logged)
	}
}
