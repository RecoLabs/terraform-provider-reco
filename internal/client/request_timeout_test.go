package client_test

import (
	"context"
	"errors"
	"fmt"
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

func TestLongReadSucceedsOnOneAttempt(t *testing.T) {
	url, calls := newSlowServer(t, 200*time.Millisecond)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithReadTimeout(5*time.Second),
		client.WithWriteTimeout(50*time.Millisecond))

	_, err := c.ListAllComplianceFrameworks(t.Context())
	if err != nil {
		t.Fatalf("read slower than a short write deadline but within the read deadline failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("read sent %d times, want 1", got)
	}
}

func TestComplexWriteSucceedsOnOneAttempt(t *testing.T) {
	url, calls := newSlowServer(t, 200*time.Millisecond)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithReadTimeout(50*time.Millisecond),
		client.WithWriteTimeout(5*time.Second))

	err := c.UpsertComplianceFramework(t.Context(), &client.UpsertComplianceFrameworkRequest{})
	if err != nil {
		t.Fatalf("write slower than the read deadline but within the write deadline failed: %v", err)
	}
	if err := c.CreateRole(t.Context(), &client.RecoCustomRole{Name: "slow"}); err != nil {
		t.Fatalf("create slower than the read deadline but within the write deadline failed: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("writes sent %d times, want 2 (one each, no retry)", got)
	}
}

func TestWriteTimeoutIsNotRetried(t *testing.T) {
	url, calls := newSlowServer(t, time.Second)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithWriteTimeout(100*time.Millisecond))

	err := c.UpsertComplianceFramework(t.Context(), &client.UpsertComplianceFrameworkRequest{})
	if !client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want a RequestTimeoutError", err)
	}
	if !strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "may still have applied it") {
		t.Errorf("error %q does not say the request was not retried and the outcome is unknown", err)
	}
	if !strings.Contains(err.Error(), "PUT /compliance-frameworks/upsert") {
		t.Errorf("error %q does not name the request", err)
	}
	createErr := c.CreateRole(t.Context(), &client.RecoCustomRole{Name: "timed-out"})
	if !client.IsRequestTimeout(createErr) {
		t.Fatalf("create got %v, want a RequestTimeoutError", createErr)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("writes sent %d times after timeouts, want 2 (no retries)", got)
	}
}

func TestOrdinaryRequestStillTimesOutAndRetries(t *testing.T) {
	url, calls := newSlowServer(t, time.Second)
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRequestTimeout(50*time.Millisecond))

	_, err := c.ListAllComplianceFrameworks(t.Context())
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
	c := client.New(url, "test-key", "test", client.WithWriteTimeout(5*time.Second))

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := c.UpsertComplianceFramework(ctx, &client.UpsertComplianceFrameworkRequest{})
	if !errors.Is(err, context.DeadlineExceeded) || client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want the caller's context error", err)
	}
}

func TestReadTimeoutAfterThrottleNamesTheEarlierError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("slow down"))
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRetryBudget(200*time.Millisecond),
		client.WithReadTimeout(5*time.Second))

	_, err := c.ListAllComplianceFrameworks(t.Context())
	if err == nil {
		t.Fatal("expected the capped retry to time out")
	}
	msg := err.Error()
	for _, want := range []string{"attempt 2", "retry budget", "earlier error", "HTTP 429"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
}

func TestReadTimeoutThatUsesTheRetryBudgetIsNotRetried(t *testing.T) {
	url, calls := newSlowServer(t, time.Second)
	const budget = 80 * time.Millisecond
	c := client.New(url, "test-key", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRequestTimeout(budget),
		client.WithRetryBudget(budget))

	_, err := c.ListAllComplianceFrameworks(t.Context())
	if err == nil || client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want a read timeout that names the retry budget", err)
	}
	if !strings.Contains(err.Error(), "no response") || !strings.Contains(err.Error(), "retry budget") {
		t.Errorf("error %q does not say the attempt timed out and the budget has no room", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("read sent %d times, want 1", got)
	}
}

func TestThrottledWriteKeepsItsFullTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		select {
		case <-time.After(400 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithRetryBudget(300*time.Millisecond),
		client.WithWriteTimeout(2*time.Second))

	err := c.UpsertComplianceFramework(t.Context(), &client.UpsertComplianceFrameworkRequest{})
	if err != nil {
		t.Fatalf("throttled write should keep its full timeout, got %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("write sent %d times, want 2", got)
	}
}

func TestWriteTimeoutAfterEarlierFailureNamesTheAttempt(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("slow down"))
			return
		}
		// A handler that only waits on r.Context() does not notice the client giving up,
		// and Close then blocks. Outlast the 80ms deadline, then return.
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test",
		client.WithRetryBackoff(noBackoff),
		client.WithWriteTimeout(80*time.Millisecond))

	err := c.UpsertComplianceFramework(t.Context(), &client.UpsertComplianceFrameworkRequest{})
	if !client.IsRequestTimeout(err) {
		t.Fatalf("got %v, want a RequestTimeoutError", err)
	}
	msg := err.Error()
	for _, want := range []string{"attempt 2", "retry budget", "HTTP 429", "may still have applied it"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "not retried") {
		t.Errorf("a retried write was described as not retried: %s", msg)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("write sent %d times, want 2", got)
	}
}

func TestRequestTimeoutErrorRoundsNearlyExactDurations(t *testing.T) {
	err := &client.RequestTimeoutError{
		Method: http.MethodPut, Path: "/x", Timeout: 5*time.Minute - 7*time.Microsecond,
	}
	if !strings.Contains(err.Error(), "5m0s") || strings.Contains(err.Error(), "999") {
		t.Fatalf("timeout was not rounded: %s", err)
	}
}

func TestTimeoutGuidanceIsTheParagraphErrorDetailAppends(t *testing.T) {
	err := &client.RequestTimeoutError{Method: http.MethodPut, Path: "/roles/update", Timeout: time.Minute}
	hint := client.TimeoutGuidance(err, client.TimeoutUpdate, "")
	if hint == "" || strings.Contains(hint, err.Error()) {
		t.Fatalf("guidance = %q, want only the recovery paragraph", hint)
	}
	if got := client.ErrorDetail(err, client.TimeoutUpdate, ""); got != err.Error()+hint {
		t.Fatalf("ErrorDetail = %q, want the error plus the guidance", got)
	}
	if got := client.TimeoutGuidance(fmt.Errorf("HTTP 400"), client.TimeoutUpdate, ""); got != "" {
		t.Fatalf("non-timeout guidance = %q, want empty", got)
	}
}

func TestErrorDetailAddsRecoveryGuidance(t *testing.T) {
	err := &client.RequestTimeoutError{Method: http.MethodPut, Path: "/roles/update", Timeout: 5 * time.Minute}
	untaint := client.ErrorDetail(err, client.TimeoutUntaint, "role-1")
	if !strings.Contains(untaint, "terraform untaint") || !strings.Contains(untaint, "role-1") {
		t.Errorf("untaint detail = %q", untaint)
	}
	update := client.ErrorDetail(err, client.TimeoutUpdate, "")
	if !strings.Contains(update, "apply again") {
		t.Errorf("update detail = %q", update)
	}
	plain := fmt.Errorf("HTTP 400")
	if got := client.ErrorDetail(plain, client.TimeoutUpdate, ""); got != plain.Error() {
		t.Errorf("non-timeout detail = %q", got)
	}
}
