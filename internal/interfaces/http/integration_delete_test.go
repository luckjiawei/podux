package httphandler

import (
	"errors"
	"reflect"
	"testing"
)

// TestRunIntegrationTeardownOrder locks the delete contract: cloudflared is
// stopped before DNS is cleaned up, and the record is deleted last.
func TestRunIntegrationTeardownOrder(t *testing.T) {
	steps := make([]string, 0, 3)

	err := runIntegrationTeardown(
		func() error {
			steps = append(steps, "terminate")
			return nil
		},
		func() (int, error) {
			steps = append(steps, "dns")
			return 2, nil
		},
		func() error {
			steps = append(steps, "record")
			return nil
		},
	)

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !reflect.DeepEqual(steps, []string{"terminate", "dns", "record"}) {
		t.Fatalf("steps = %#v, want terminate -> dns -> record", steps)
	}
}

// TestRunIntegrationTeardownStopsAtFailure makes sure a failed step aborts the
// chain, so a broken DNS cleanup never deletes the record half-way.
func TestRunIntegrationTeardownStopsAtFailure(t *testing.T) {
	stopErr := errors.New("stop failed")
	dnsErr := errors.New("dns failed")

	t.Run("stop failure", func(t *testing.T) {
		steps := make([]string, 0, 3)
		err := runIntegrationTeardown(
			func() error { steps = append(steps, "terminate"); return stopErr },
			func() (int, error) { steps = append(steps, "dns"); return 0, nil },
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
		steps := make([]string, 0, 3)
		err := runIntegrationTeardown(
			func() error { steps = append(steps, "terminate"); return nil },
			func() (int, error) { steps = append(steps, "dns"); return 1, dnsErr },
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
