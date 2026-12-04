package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/recolabs/terraform-provider-reco/internal/client"
)

// newSlowServer answers every request after delay (or when the client gives up) and counts requests.
func newSlowServer(t *testing.T, delay time.Duration) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-time.After(delay):
			_, _ = w.Write([]byte(`{"complianceFrameworks":[],"totalResults":"0","itemsPerPage":"0"}`))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func TestUpsertComplianceFrameworkGetsSlowRequestTimeout(t *testing.T) {
	url, calls := newSlowServer(t, 200*time.Millisecond)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRequestTimeout(50*time.Millisecond),
		client.WithSlowRequestTimeout(5*time.Second))

	err := c.UpsertComplianceFramework(context.Background(), &client.UpsertComplianceFrameworkRequest{})
	if err != nil {
		t.Fatalf("upsert slower than the ordinary timeout but within the slow one failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("upsert sent %d times, want 1", got)
	}
}

func TestUpsertComplianceFrameworkNotRetriedAfterTimeout(t *testing.T) {
	url, calls := newSlowServer(t, time.Second)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithSlowRequestTimeout(100*time.Millisecond))

	err := c.UpsertComplianceFramework(context.Background(), &client.UpsertComplianceFrameworkRequest{})
	if !client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want a RequestTimeoutError", err)
	}
	if !strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "may still have applied it") {
		t.Errorf("error %q does not say the request was not retried and the outcome is unknown", err)
	}
	if !strings.Contains(err.Error(), "PUT /compliance-frameworks/upsert") {
		t.Errorf("error %q does not name the request", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("upsert sent %d times after a timeout, want 1 (no retry)", got)
	}
}

func TestOrdinaryRequestStillTimesOutAndRetries(t *testing.T) {
	url, calls := newSlowServer(t, time.Second)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRequestTimeout(50*time.Millisecond))

	_, err := c.ListAllComplianceFrameworks(context.Background())
	if err == nil {
		t.Fatal("list slower than the ordinary timeout succeeded")
	}
	if client.IsRequestTimeout(err) {
		t.Errorf("ordinary request returned a no-retry RequestTimeoutError: %v", err)
	}
	if got := calls.Load(); got != int32(client.MaxAttempts) {
		t.Errorf("list sent %d times, want %d (timeouts are retried for safe methods)", got, client.MaxAttempts)
	}
}

func TestCallerCancellationIsNotReportedAsTimeout(t *testing.T) {
	url, _ := newSlowServer(t, time.Second)
	c := client.New(url, "test-key", "test", client.WithSlowRequestTimeout(5*time.Second))

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.UpsertComplianceFramework(ctx, &client.UpsertComplianceFrameworkRequest{})
	if !errors.Is(err, context.DeadlineExceeded) || client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want the caller's context error", err)
	}
}
