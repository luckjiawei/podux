package httphandler

import (
	"bytes"
	"errors"
	"log/slog"
	"reflect"
	"testing"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

// TestRunIntegrationTeardownOrder locks the synchronous delete contract: stop
// cloudflared first, then remove the DNS records, then mark the record as
// deleting. Tunnel and record removal happen later in the background.
func TestRunIntegrationTeardownOrder(t *testing.T) {
	steps := make([]string, 0, 3)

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
			steps = append(steps, "status")
			return nil
		},
	)

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !reflect.DeepEqual(steps, []string{"terminate", "dns", "status"}) {
		t.Fatalf("steps = %#v, want terminate -> dns -> status", steps)
	}
}

// TestRunIntegrationTeardownStopsAtFailure makes sure a failed stop or DNS
// cleanup aborts the chain before the record is marked deleting, so the record
// stays untouched and the whole delete can be retried.
func TestRunIntegrationTeardownStopsAtFailure(t *testing.T) {
	stopErr := errors.New("stop failed")
	dnsErr := errors.New("dns failed")

	t.Run("stop failure", func(t *testing.T) {
		steps := make([]string, 0, 3)
		err := runIntegrationTeardown(
			discardLogger(),
			func() error { steps = append(steps, "terminate"); return stopErr },
			func() (int, error) { steps = append(steps, "dns"); return 0, nil },
			func() error { steps = append(steps, "status"); return nil },
		)
		if !errors.Is(err, stopErr) {
			t.Fatalf("err = %v, want %v", err, stopErr)
		}
		if !reflect.DeepEqual(steps, []string{"terminate"}) {
			t.Fatalf("steps = %#v, want only terminate", steps)
		}
	})

	t.Run("dns failure", func(t *testing.T) {
		steps := make([]string, 0, 3)
		err := runIntegrationTeardown(
			discardLogger(),
			func() error { steps = append(steps, "terminate"); return nil },
			func() (int, error) { steps = append(steps, "dns"); return 1, dnsErr },
			func() error { steps = append(steps, "status"); return nil },
		)
		if !errors.Is(err, dnsErr) {
			t.Fatalf("err = %v, want %v", err, dnsErr)
		}
		if !reflect.DeepEqual(steps, []string{"terminate", "dns"}) {
			t.Fatalf("steps = %#v, want terminate then dns only", steps)
		}
	})
}

// TestRunIntegrationCleanupOrder locks the background cleanup contract: delete
// the Cloudflare tunnel, drop its metadata reference, delete the th_tunnels
// rows, and finally delete the integration record.
func TestRunIntegrationCleanupOrder(t *testing.T) {
	steps := make([]string, 0, 4)

	step, err := runIntegrationCleanup(
		func() error { steps = append(steps, "tunnel"); return nil },
		func() error { steps = append(steps, "forget"); return nil },
		func() error { steps = append(steps, "tunnel_rows"); return nil },
		func() error { steps = append(steps, "record"); return nil },
	)

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if step != "" {
		t.Fatalf("step = %q, want empty", step)
	}
	if !reflect.DeepEqual(steps, []string{"tunnel", "forget", "tunnel_rows", "record"}) {
		t.Fatalf("steps = %#v, want tunnel -> forget -> tunnel_rows -> record", steps)
	}
}

// TestRunIntegrationCleanupTunnelFailureKeepsRecord locks the "never half-delete"
// rule for the background phase: when Cloudflare still refuses to delete the
// tunnel, the failure is reported with step=tunnel and the record is kept so the
// user can retry the cleanup.
func TestRunIntegrationCleanupTunnelFailureKeepsRecord(t *testing.T) {
	tunnelErr := errors.New("This tunnel has active connections")

	steps := make([]string, 0, 4)
	step, err := runIntegrationCleanup(
		func() error { steps = append(steps, "tunnel"); return tunnelErr },
		func() error { steps = append(steps, "forget"); return nil },
		func() error { steps = append(steps, "tunnel_rows"); return nil },
		func() error { steps = append(steps, "record"); return nil },
	)

	if !errors.Is(err, tunnelErr) {
		t.Fatalf("err = %v, want %v", err, tunnelErr)
	}
	if step != "tunnel" {
		t.Fatalf("step = %q, want tunnel", step)
	}
	if !reflect.DeepEqual(steps, []string{"tunnel"}) {
		t.Fatalf("steps = %#v, want the record step to be skipped", steps)
	}
}

// TestRunIntegrationCleanupRecordFailureReportsStep makes sure a local delete
// failure is reported as the record step, so the caller keeps the record and
// the log says where it stopped.
func TestRunIntegrationCleanupRecordFailureReportsStep(t *testing.T) {
	deleteErr := errors.New("database is locked")

	step, err := runIntegrationCleanup(
		func() error { return nil },
		func() error { return nil },
		func() error { return nil },
		func() error { return deleteErr },
	)

	if !errors.Is(err, deleteErr) {
		t.Fatalf("err = %v, want %v", err, deleteErr)
	}
	if step != "record" {
		t.Fatalf("step = %q, want record", step)
	}
}
