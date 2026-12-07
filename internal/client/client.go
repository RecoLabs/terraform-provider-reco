package client

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	// defaultAttemptTimeout bounds one attempt of every read and every write. A large list and a
	// complex write (a compliance framework upsert of about 45 controls and 200 posture checks) both
	// outlast a 30s deadline. Five minutes lets that attempt finish instead of sending it again.
	defaultAttemptTimeout = 5 * time.Minute

	// MaxAttempts is how many times a request is tried before giving up on a retryable failure
	// (429, or 5xx for requests that are safe to repeat). With the default backoff the waits add up
	// to at least 63s, enough to ride out a per-minute rate-limit window.
	MaxAttempts = 7

	// defaultRetryBudget caps the wall-clock time one request may spend, retries included.
	// Five minutes is long enough to wait out a Retry-After of maxRetryAfter more than once,
	// which is what a key needs after a burst of 429s, and short enough that a plan still ends.
	defaultRetryBudget = 5 * time.Minute

	maxBackoff    = 32 * time.Second
	maxRetryAfter = 2 * time.Minute

	// DefaultWriteInterval and DefaultReadInterval are the spacing the provider keeps between requests.
	// The Reco API limits each API key to 20 writes (create, update, delete) and 200 requests in total
	// per minute, and every rejected request counts as a strike: 5 strikes lock the key out for a
	// minute, 10 for five minutes and 20 for half an hour. Staying under the limits is far cheaper than
	// retrying after a 429. 4s is 15 writes a minute and 600ms is 100 reads a minute, which leaves
	// room for the provider, a sweeper, and a destroy check to share one key.
	DefaultWriteInterval = 4 * time.Second
	DefaultReadInterval  = 600 * time.Millisecond

	// automationRuleVisibilityWait is how long a read waits for a rule that was just written.
	// Create stores the rule in Postgres; the list reads ClickHouse, which can lag. 20s sits in
	// the 15-30s window that covers that lag without holding the acceptance suite for a minute.
	automationRuleVisibilityWait = 20 * time.Second

	// automationRuleSettleWait is how long an update or delete waits for that replica.
	// OpenTofu applies the next step as soon as the previous one returns, and the row can
	// stay invisible, or still listed, for longer than the read window. Two minutes matches
	// the acceptance destroy check.
	automationRuleSettleWait = 2 * time.Minute
)

type Client struct {
	baseURL    string
	pageSize   int64
	httpClient *http.Client
	backoff    func(attempt int) time.Duration

	readTimeout  time.Duration // per attempt, for reads (GET)
	writeTimeout time.Duration // per attempt, for writes and other methods that can change Reco

	retryBudget time.Duration
	readPacer   *pacer
	writePacer  *pacer
}

// defaultReadPacer and defaultWritePacer are shared by every client of the real API in this
// process. Separate clients (the provider, sweepers, destroy checks) otherwise each send
// their first request immediately and trip the rate limit together.
var (
	defaultReadPacer  = &pacer{interval: DefaultReadInterval}
	defaultWritePacer = &pacer{interval: DefaultWriteInterval}
)

// Option customizes a Client created by New.
type Option func(*Client)

// WithRetryBackoff overrides how long to wait before retry attempt n (n starts at 1).
// Tests use it to avoid sleeping between retries.
func WithRetryBackoff(fn func(attempt int) time.Duration) Option {
	return func(c *Client) { c.backoff = fn }
}

// WithRequestTimeout overrides how long one attempt of every read and every write may take.
// Tests use it to exercise timeouts without waiting for the default.
func WithRequestTimeout(d time.Duration) Option {
	return func(c *Client) {
		c.readTimeout = d
		c.writeTimeout = d
	}
}

// WithReadTimeout overrides how long one attempt of a read (GET) may take.
func WithReadTimeout(d time.Duration) Option {
	return func(c *Client) { c.readTimeout = d }
}

// WithWriteTimeout overrides how long one attempt of a write may take. A write that reaches this
// deadline is not retried: Reco may already be applying it.
func WithWriteTimeout(d time.Duration) Option {
	return func(c *Client) { c.writeTimeout = d }
}

// WithRetryBudget overrides the total wall-clock time a single request may spend, retries included.
// A retry whose wait would end past the budget is not attempted; the last error is returned instead.
func WithRetryBudget(d time.Duration) Option {
	return func(c *Client) { c.retryBudget = d }
}

// WithRequestPacing spaces requests at least readInterval (GET) and writeInterval (everything else)
// apart, across all goroutines sharing the client, so the client stays under the API's rate limits
// instead of being throttled. The default intervals use the process-wide pacers, so every client
// of the real API in this process shares one rate limit. Any other interval gets its own pacer.
// A zero interval disables pacing for that kind of request.
func WithRequestPacing(readInterval, writeInterval time.Duration) Option {
	return func(c *Client) {
		c.readPacer = pacerWithInterval(defaultReadPacer, readInterval, DefaultReadInterval)
		c.writePacer = pacerWithInterval(defaultWritePacer, writeInterval, DefaultWriteInterval)
	}
}

// pacerWithInterval returns the process-wide pacer when interval is the standard one.
// A client that asks for a different interval must not move the shared schedule.
func pacerWithInterval(shared *pacer, interval, standard time.Duration) *pacer {
	if interval == standard {
		return shared
	}
	return &pacer{interval: interval}
}

// pacer hands out request slots a fixed interval apart.
type pacer struct {
	interval time.Duration

	mu   sync.Mutex
	next time.Time
}

// reserve books the next free slot and returns how long to wait for it.
func (p *pacer) reserve(now time.Time) time.Duration {
	if p == nil || p.interval <= 0 {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	slot := p.next
	if slot.Before(now) {
		slot = now
	}
	p.next = slot.Add(p.interval)
	return slot.Sub(now)
}

// pace waits for the next request slot of this kind. Slots are booked back to back, so with many
// requests in flight (Terraform applies resources in parallel) a request can queue for minutes; waits
// of a second or more are logged so a paced apply does not look hung.
func (c *Client) pace(ctx context.Context, method, path string) error {
	d := c.pacerFor(method).reserve(time.Now())
	if d <= 0 {
		return nil
	}
	if d >= time.Second {
		tflog.Info(ctx, "Waiting for a request slot to stay under the Reco API rate limits", map[string]any{
			"method": method,
			"path":   path,
			"wait":   d.Round(100 * time.Millisecond).String(),
		})
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("canceled while waiting %s for a rate-limit slot (%s %s): %w", d.Round(time.Millisecond), method, path, ctx.Err())
	case <-time.After(d):
		return nil
	}
}

func (c *Client) pacerFor(method string) *pacer {
	if method == http.MethodGet {
		return c.readPacer
	}
	return c.writePacer
}

// defaultBackoff waits 1s, 2s, 4s, ... capped at maxBackoff, plus up to half again as jitter so
// several clients that were throttled together do not retry in lockstep. The jitter is added on top
// so the waits never add up to less than the documented window.
func defaultBackoff(attempt int) time.Duration {
	d := min(time.Duration(1)<<max(attempt-1, 0)*time.Second, maxBackoff)
	return d + rand.N(d/2+1)
}

// retryAfter reads the Retry-After header (delta-seconds or an HTTP date); 0 means absent or unusable.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.Atoi(v); err == nil {
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxRetryAfter)
}

func (c *Client) WithPageSize(n int64) *Client {
	c.pageSize = n
	return c
}

func (c *Client) effectivePageSize() int64 {
	if c.pageSize > 0 {
		return c.pageSize
	}
	return 1000
}

func New(baseURL, apiKey, version string, opts ...Option) *Client {
	transport := &userAgentTransport{
		base:      http.DefaultTransport,
		userAgent: fmt.Sprintf("reco-tf-provider/%s", version),
		apiKey:    apiKey,
	}
	c := &Client{
		baseURL: baseURL,
		// No client-wide Timeout: each attempt gets its own deadline in attempt, so reads and writes
		// can wait longer than one shared client timeout.
		httpClient: &http.Client{
			Transport: transport,
		},
		backoff:      defaultBackoff,
		retryBudget:  defaultRetryBudget,
		readTimeout:  defaultAttemptTimeout,
		writeTimeout: defaultAttemptTimeout,
	}
	// Pace every client that talks to the real API, including sweepers and acceptance
	// destroy checks. Those call New directly; without pacing they burst past the
	// per-key limit and the whole suite starts receiving 429s. Options can still
	// replace the pacers. Loopback fakes are not limited.
	if !loopbackBaseURL(baseURL) {
		c.readPacer = defaultReadPacer
		c.writePacer = defaultWritePacer
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func loopbackBaseURL(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type userAgentTransport struct {
	base      http.RoundTripper
	userAgent string
	apiKey    string
}

func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	if req.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return t.base.RoundTrip(req)
}

func (c *Client) apiURL(path string) string {
	return c.baseURL + "/api/v1/external-api" + path
}

// waitToRetry sleeps before retry number attempt, using the server's Retry-After hint when there is
// one. It fails instead of sleeping when the wait would end past the retry deadline.
// A hint within maxRetryAfter is waited when the configured budget is at least that long, even if
// earlier attempts already used part of the budget. A shorter budget still fails immediately.
func (c *Client) waitToRetry(ctx context.Context, attempt int, serverHint time.Duration, deadline time.Time, lastErr error) error {
	wait, source := c.backoff(attempt), "backoff"
	if serverHint > 0 {
		wait, source = serverHint, "retry-after"
	}
	pastDeadline := time.Now().Add(wait).After(deadline)
	honorHint := serverHint > 0 && serverHint <= maxRetryAfter && c.retryBudget >= serverHint
	if pastDeadline && !honorHint {
		note := ""
		if serverHint > 0 {
			note = fmt.Sprintf("; the server asked to wait %s, which exceeds it", serverHint)
		}
		return fmt.Errorf("after %d attempts (retry time limit of %s reached%s): %w", attempt, c.retryBudget, note, lastErr)
	}
	// Without this a throttled plan or apply looks hung for up to the retry budget.
	tflog.Warn(ctx, "Reco API request failed with a retryable error; waiting before retrying", map[string]any{
		"attempt":      attempt,
		"max_attempts": MaxAttempts,
		"wait":         wait.String(),
		"wait_source":  source,
		"error":        lastErr.Error(),
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	// Reads can be repeated when another attempt still fits in the retry budget. A write that gets
	// no response may already be applied, so its timeout is not retried: sending it again only
	// queues the same work behind the attempt still running.
	opts := sendOptions{timeout: c.writeTimeout, retryTimeouts: false}
	if method == http.MethodGet || method == http.MethodHead {
		opts = sendOptions{timeout: c.readTimeout, retryTimeouts: true}
	}
	return c.send(ctx, opts, method, path, body, out)
}

type sendOptions struct {
	timeout       time.Duration // per attempt. Later reads are capped to the retry budget; writes are not.
	retryTimeouts bool          // retry a timeout when another full attempt still fits in the budget
}

// RequestTimeoutError reports a write that got no complete response within its per-attempt
// timeout. The server may still have applied it. Attempts, RetryBudget and Earlier are set
// when this attempt was not the first, so the diagnostic names the earlier failure.
type RequestTimeoutError struct {
	Method      string
	Path        string
	Timeout     time.Duration
	Attempts    int
	RetryBudget time.Duration
	Earlier     error
}

func (e *RequestTimeoutError) Error() string {
	base := fmt.Sprintf("%s %s: no response from the Reco API within %s", e.Method, e.Path, displayTimeout(e.Timeout))
	if e.Attempts <= 1 {
		return base + "; the request was not retried, and Reco may still have applied it"
	}
	msg := base + fmt.Sprintf("; attempt %d within the %s retry budget", e.Attempts, e.RetryBudget)
	if e.Earlier != nil {
		msg += fmt.Sprintf("; earlier error: %s", e.Earlier)
	}
	return msg + "; Reco may still have applied it"
}

// displayTimeout rounds a timeout of at least a second so a budget measured a few
// microseconds early is reported as 5m0s rather than 4m59.999993s.
func displayTimeout(d time.Duration) time.Duration {
	if d >= time.Second {
		return d.Round(time.Second)
	}
	return d
}

// IsRequestTimeout reports whether err is a RequestTimeoutError.
func IsRequestTimeout(err error) bool {
	_, ok := errors.AsType[*RequestTimeoutError](err)
	return ok
}

// TimeoutRecovery selects the Terraform recovery steps appended to a timed-out write.
type TimeoutRecovery int

const (
	// TimeoutCreate is a create that failed before an ID was stored.
	TimeoutCreate TimeoutRecovery = iota
	// TimeoutUntaint is a create that already stored an ID, so Terraform will taint the resource.
	TimeoutUntaint
	// TimeoutUpdate is an update. State still holds the previous values.
	TimeoutUpdate
	// TimeoutDelete is a delete that may already have removed the resource.
	TimeoutDelete
)

// TimeoutGuidance returns the recovery paragraph for a timed-out request, including the
// leading blank line. It is empty when err is not a RequestTimeoutError, so callers append
// it instead of cutting the error text back off ErrorDetail.
func TimeoutGuidance(err error, recovery TimeoutRecovery, id string) string {
	if !IsRequestTimeout(err) {
		return ""
	}
	switch recovery {
	case TimeoutUntaint:
		return fmt.Sprintf("\n\nThe resource was created (ID %s), but whether Reco saved the rest of this "+
			"change is unknown. Terraform marks it tainted, so the next apply would delete it and create it again. "+
			"To keep it instead, run `terraform untaint` on this resource and apply again.", id)
	case TimeoutDelete:
		return "\n\nWhether Reco deleted the resource is unknown. Apply again to retry the delete."
	case TimeoutCreate:
		return "\n\nWhether Reco created the resource is unknown. Check Reco before applying again, " +
			"so a second apply does not create a duplicate."
	case TimeoutUpdate:
		return "\n\nWhether Reco saved this change is unknown. State keeps the previous values, " +
			"so the next plan shows the change again; apply again to send it again."
	default:
		return ""
	}
}

// ErrorDetail returns err's text. A RequestTimeoutError also explains how to recover in Terraform.
// id is the resource ID already stored in state; it is used for TimeoutUntaint.
func ErrorDetail(err error, recovery TimeoutRecovery, id string) string {
	if err == nil {
		return ""
	}
	return err.Error() + TimeoutGuidance(err, recovery, id)
}

func (c *Client) send(ctx context.Context, opts sendOptions, method, path string, body, out any) error {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
	}

	var lastErr error
	var serverHint time.Duration // Retry-After from the previous attempt, if the server sent one
	var deadline time.Time       // set once the first request is admitted, so time spent pacing is not retry time
	for attempt := range MaxAttempts {
		if attempt > 0 {
			if err := c.waitToRetry(ctx, attempt, serverHint, deadline, lastErr); err != nil {
				return err
			}
			serverHint = 0
		}
		if err := c.pace(ctx, method, path); err != nil {
			return err
		}
		if attempt == 0 {
			deadline = time.Now().Add(c.retryBudget)
		}
		// Later read attempts are capped to the time left in the budget, so one read cannot
		// start a fresh full timeout after the budget is nearly spent. Attempt 0 is not capped:
		// the budget was just set, and shaving off the nanoseconds since then reports
		// 4m59.999993s instead of 5m0s. Writes are not capped. A 429 or 5xx retry of a slow
		// upsert must keep its full write timeout; a shorter one would time out and be treated
		// as final even though Reco had applied nothing.
		timeout := opts.timeout
		if attempt > 0 && opts.retryTimeouts {
			if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
				timeout = remaining
			}
		}

		status, respHeader, respBody, err := c.attempt(ctx, timeout, method, path, bodyBytes)
		if err != nil {
			if stop, ret := c.attemptFailed(ctx, opts, method, path, timeout, attempt, deadline, lastErr, err); stop {
				return ret
			}
			lastErr = err
			continue
		}

		if status == http.StatusTooManyRequests ||
			(status >= 500 && method != http.MethodPost) {
			lastErr = fmt.Errorf("HTTP %d: %s", status, string(respBody))
			serverHint = retryAfter(respHeader, time.Now())
			continue
		}

		if status == http.StatusNotFound {
			return &NotFoundError{Message: fmt.Sprintf("HTTP 404: %s", string(respBody))}
		}

		if status < 200 || status >= 300 {
			return fmt.Errorf("HTTP %d: %s", status, string(respBody))
		}

		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("unmarshal response: %w", err)
			}
		}
		return nil
	}
	return fmt.Errorf("after %d attempts: %w", MaxAttempts, lastErr)
}

// attemptFailed reports whether this transport error ends the request. A caller's cancel is
// returned as itself. A write timeout is not retried. A read timeout is retried only when
// another full attempt still fits in the budget.
func (c *Client) attemptFailed(
	ctx context.Context, opts sendOptions, method, path string, timeout time.Duration,
	attempt int, deadline time.Time, lastErr, err error,
) (bool, error) {
	if ctx.Err() != nil {
		return true, err
	}
	timedOut := errors.Is(err, context.DeadlineExceeded)
	if timedOut && !opts.retryTimeouts {
		return true, requestTimeout(method, path, timeout, attempt, c.retryBudget, lastErr)
	}
	if timedOut && !c.anotherAttemptFits(deadline, opts.timeout, attempt+1) {
		msg := fmt.Sprintf("%s %s: no response from the Reco API within %s; another attempt would pass the %s retry budget",
			method, path, displayTimeout(timeout), c.retryBudget)
		if attempt > 0 {
			msg += fmt.Sprintf("; attempt %d", attempt+1)
			if lastErr != nil {
				msg += fmt.Sprintf("; earlier error: %s", lastErr)
			}
		}
		return true, fmt.Errorf("%s: %w", msg, err)
	}
	// POST is not idempotent; the server may already have applied the request.
	if method == http.MethodPost {
		return true, err
	}
	return false, nil
}

// requestTimeout builds the error for a write that got no response. A later attempt records
// how many tries ran, the retry budget, and the previous failure.
func requestTimeout(method, path string, timeout time.Duration, attempt int, budget time.Duration, earlier error) error {
	rte := &RequestTimeoutError{Method: method, Path: path, Timeout: timeout}
	if attempt > 0 {
		rte.Attempts = attempt + 1
		rte.RetryBudget = budget
		rte.Earlier = earlier
	}
	return rte
}

// anotherAttemptFits reports whether a retry wait plus one more full attempt still ends
// by the retry deadline. A timeout that consumed the budget is not retried.
func (c *Client) anotherAttemptFits(deadline time.Time, attemptTimeout time.Duration, nextAttempt int) bool {
	return time.Until(deadline) >= c.backoff(nextAttempt)+attemptTimeout
}

// attempt sends one request and reads the whole response within timeout.
func (c *Client) attempt(
	ctx context.Context, timeout time.Duration, method, path string, bodyBytes []byte,
) (statusCode int, header http.Header, respBody []byte, err error) {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reqBody io.Reader
	if bodyBytes != nil {
		reqBody = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(attemptCtx, method, c.apiURL(path), reqBody)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	respBody, err = io.ReadAll(http.MaxBytesReader(nil, resp.Body, 64<<20))
	_ = resp.Body.Close()
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read response body: %w", err)
	}
	return resp.StatusCode, resp.Header, respBody, nil
}

type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string { return e.Message }

func IsNotFound(err error) bool {
	_, ok := errors.AsType[*NotFoundError](err)
	return ok
}

func scimQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func (c *Client) CreateUser(ctx context.Context, user *RecoUser) (*RecoUser, error) {
	var created RecoUser
	if err := c.do(ctx, http.MethodPost, "/reco-users/create", CreateRecoUserRequest{User: *user}, &created); err != nil {
		return nil, err
	}
	return &created, nil
}

func (c *Client) GetUserByID(ctx context.Context, userID string) (*RecoUser, error) {
	filter := "userId eq " + scimQuote(userID)
	users, err := c.listUsers(ctx, filter, 0, 2)
	if err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("user with userId %q not found", userID)}
	}
	return &users[0], nil
}

func (c *Client) GetUserByEmail(ctx context.Context, email string) (*RecoUser, error) {
	filter := "emailAddress eq " + scimQuote(email)
	users, err := c.listUsers(ctx, filter, 0, 2)
	if err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("user with email %q not found", email)}
	}
	if len(users) > 1 {
		return nil, fmt.Errorf("ambiguous: %d users found for email %q", len(users), email)
	}
	return &users[0], nil
}

func (c *Client) UpdateUser(ctx context.Context, req *UpdateRecoUserRequest) error {
	return c.do(ctx, http.MethodPut, "/reco-users/update", req, nil)
}

func (c *Client) DeleteUser(ctx context.Context, userID string) error {
	return c.do(ctx, http.MethodDelete, "/reco-users/"+url.PathEscape(userID), nil, nil)
}

func (c *Client) listUsers(ctx context.Context, filter string, startIndex, count int64) ([]RecoUser, error) {
	path := "/reco-users/list"
	params := url.Values{}
	if filter != "" {
		params.Set("filters", filter)
	}
	if count > 0 {
		params.Set("count", fmt.Sprintf("%d", count))
	}
	if startIndex > 0 {
		params.Set("startIndex", fmt.Sprintf("%d", startIndex))
	}
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var resp listRecoUsersResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Users, nil
}

func (c *Client) ListAllUsers(ctx context.Context, filter string) ([]RecoUser, error) {
	basePath := "/reco-users/list"
	if filter != "" {
		params := url.Values{}
		params.Set("filters", filter)
		basePath += "?" + params.Encode()
	}
	return paginateList[RecoUser](ctx, c, basePath, func(r json.RawMessage) ([]RecoUser, int64, error) {
		var resp listRecoUsersResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		return resp.Users, int64(resp.Total), nil
	})
}

func (c *Client) CreateRole(ctx context.Context, role *RecoCustomRole) error {
	return c.do(ctx, http.MethodPost, "/roles/create", CreateRecoCustomRoleRequest{Role: *role}, nil)
}

func (c *Client) GetRoleByName(ctx context.Context, name string) (*RecoRole, error) {
	filter := "name eq " + scimQuote(name)
	params := url.Values{}
	params.Set("filters", filter)
	path := "/roles/list?" + params.Encode()
	var resp listRecoRolesResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.Roles) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("role with name %q not found", name)}
	}
	if len(resp.Roles) > 1 {
		return nil, fmt.Errorf("ambiguous: %d roles found for name %q", len(resp.Roles), name)
	}
	return &resp.Roles[0], nil
}

func (c *Client) UpdateRole(ctx context.Context, role *RecoCustomRole, originalName string) error {
	req := UpdateRecoCustomRoleRequest{Role: *role, OriginalName: originalName}
	return c.do(ctx, http.MethodPut, "/roles/update", req, nil)
}

func (c *Client) DeleteRole(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/roles/"+url.PathEscape(name), nil, nil)
}

func (c *Client) ListAllRoles(ctx context.Context) ([]RecoRole, error) {
	var resp listRecoRolesResponse
	if err := c.do(ctx, http.MethodGet, "/roles/list", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Roles, nil
}

func (c *Client) CreatePostureCheck(ctx context.Context, def *PostureCheckDefinition) (string, error) {
	var resp CreatePostureCheckResponse
	if err := c.do(ctx, http.MethodPost, "/posture-checks/create", CreatePostureCheckRequest{Definition: *def}, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) GetPostureCheckByID(ctx context.Context, id string) (*PostureCheck, error) {
	filter := "id eq " + scimQuote(id)
	params := url.Values{}
	params.Set("filters", filter)
	path := "/posture-checks/list?" + params.Encode()
	var resp listPostureChecksResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.PostureChecks) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("posture check with id %q not found", id)}
	}
	return &resp.PostureChecks[0], nil
}

func (c *Client) GetPostureCheckDefinition(ctx context.Context, id string) (*PostureCheckDefinition, error) {
	var resp getPostureCheckResponse
	if err := c.do(ctx, http.MethodGet, "/posture-checks/"+url.PathEscape(id), nil, &resp); err != nil {
		return nil, err
	}
	return &resp.Definition, nil
}

func (c *Client) UpdatePostureCheck(ctx context.Context, id string, def *PostureCheckDefinition) error {
	return c.do(ctx, http.MethodPut, "/posture-checks/update", UpdatePostureCheckRequest{ID: id, Definition: *def}, nil)
}

func (c *Client) DeletePostureCheck(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/posture-checks/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListAllPostureChecks(ctx context.Context) ([]PostureCheck, error) {
	return paginateList[PostureCheck](ctx, c, "/posture-checks/list", func(r json.RawMessage) ([]PostureCheck, int64, error) {
		var resp listPostureChecksResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.PostureChecks, total, nil
	})
}

func (c *Client) CreateComplianceFramework(ctx context.Context, def *ComplianceFrameworkDefinition) (string, error) {
	var resp CreateComplianceFrameworkResponse
	if err := c.do(ctx, http.MethodPost, "/compliance-frameworks/create", CreateComplianceFrameworkRequest{Definition: *def}, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// uncachedComplianceFilter appends a clause that is true for every framework but is different on every call.
//
// The API serves compliance framework lists from a cache that is keyed by the whole query and lasts for minutes,
// and creating, updating or deleting a framework does not invalidate it. Repeating a query after a write could
// therefore return the framework as it was before, so a change made by Terraform, or by someone else in the UI,
// would stay invisible until the entry expired. A query that has never been made has no entry.
func uncachedComplianceFilter(filter string) string {
	var nonce [8]byte
	_, _ = cryptorand.Read(nonce[:])
	clause := "title ne " + scimQuote("reco-tf-"+hex.EncodeToString(nonce[:]))
	if filter == "" {
		return clause
	}
	return filter + " and " + clause
}

// GetComplianceFrameworkByID returns the framework's metadata. The API has no
// way to read its controls.
func (c *Client) GetComplianceFrameworkByID(ctx context.Context, id string) (*ComplianceFramework, error) {
	params := url.Values{}
	params.Set("filters", uncachedComplianceFilter("id eq "+scimQuote(id)))
	var resp listComplianceFrameworksResponse
	if err := c.do(ctx, http.MethodGet, "/compliance-frameworks/list?"+params.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.ComplianceFrameworks) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("compliance framework with id %q not found", id)}
	}
	return &resp.ComplianceFrameworks[0], nil
}

// UpsertComplianceFramework replaces the framework's metadata and all of its
// controls. The framework's active state is only applied on creation.
func (c *Client) UpsertComplianceFramework(ctx context.Context, req *UpsertComplianceFrameworkRequest) error {
	if req.Controls == nil {
		req.Controls = []ComplianceControl{}
	}
	return c.do(ctx, http.MethodPut, "/compliance-frameworks/upsert", req, nil)
}

func (c *Client) ListAllComplianceFrameworks(ctx context.Context) ([]ComplianceFramework, error) {
	params := url.Values{}
	params.Set("filters", uncachedComplianceFilter(""))
	basePath := "/compliance-frameworks/list?" + params.Encode()
	return paginateList[ComplianceFramework](ctx, c, basePath, func(r json.RawMessage) ([]ComplianceFramework, int64, error) {
		var resp listComplianceFrameworksResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.ComplianceFrameworks, total, nil
	})
}

func (c *Client) DeleteComplianceFramework(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/compliance-frameworks/"+url.PathEscape(id), nil, nil)
}

func (c *Client) CreateThreatDetectionPolicy(ctx context.Context, def *ThreatDetectionPolicyDefinition, instanceToStatus map[string]string) (string, error) {
	var resp CreateThreatDetectionPolicyResponse
	if err := c.do(ctx, http.MethodPost, "/policies/create", CreateThreatDetectionPolicyRequest{
		Definition:       *def,
		InstanceToStatus: instanceToStatus,
	}, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) GetThreatDetectionPolicyByID(ctx context.Context, id string) (*ThreatDetectionPolicy, error) {
	filter := "id eq " + scimQuote(id)
	params := url.Values{}
	params.Set("filters", filter)
	path := "/policies/list?" + params.Encode()
	var resp listThreatDetectionPoliciesResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.Policies) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("policy with id %q not found", id)}
	}
	return &resp.Policies[0], nil
}

func (c *Client) UpdateThreatDetectionPolicy(ctx context.Context, id string, def *ThreatDetectionPolicyDefinition) error {
	return c.do(ctx, http.MethodPut, "/policies/update", UpdateThreatDetectionPolicyRequest{ID: id, Definition: *def}, nil)
}

func (c *Client) DeleteThreatDetectionPolicy(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/policies/"+url.PathEscape(id), nil, nil)
}

func (c *Client) CreateThreatDetectionExclusion(ctx context.Context, req *CreateThreatDetectionExclusionRequest) (string, error) {
	var resp CreateThreatDetectionExclusionResponse
	if err := c.do(ctx, http.MethodPost, "/exclusions/create", req, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) GetThreatDetectionExclusionByID(ctx context.Context, id string) (*ThreatDetectionExclusion, error) {
	params := url.Values{}
	params.Set("filters", "id eq "+scimQuote(id))
	var resp listThreatDetectionExclusionsResponse
	if err := c.do(ctx, http.MethodGet, "/exclusions/list?"+params.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.Exclusions) == 0 {
		return nil, &NotFoundError{Message: fmt.Sprintf("exclusion with id %q not found", id)}
	}
	return &resp.Exclusions[0], nil
}

func (c *Client) UpdateThreatDetectionExclusion(ctx context.Context, req *UpdateThreatDetectionExclusionRequest) error {
	return c.do(ctx, http.MethodPut, "/exclusions/update", req, nil)
}

func (c *Client) SetThreatDetectionExclusionState(ctx context.Context, req SetThreatDetectionExclusionStateRequest) error {
	return c.do(ctx, http.MethodPut, "/exclusions/"+url.PathEscape(req.ID)+"/state", req, nil)
}

func (c *Client) DeleteThreatDetectionExclusion(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/exclusions/"+url.PathEscape(id), nil, nil)
}

func (c *Client) CreateAutomationRule(ctx context.Context, req *CreateAutomationRuleRequest) (*AutomationRule, error) {
	var resp AutomationRuleResponse
	if err := c.do(ctx, http.MethodPost, "/automation-rules/create", req, &resp); err != nil {
		return nil, err
	}
	if resp.AutomationRule.ID == "" {
		return nil, errors.New("create automation rule returned no id")
	}
	return &resp.AutomationRule, nil
}

func (c *Client) GetAutomationRuleByID(ctx context.Context, id string) (*AutomationRule, error) {
	return c.readAutomationRule(ctx, id, automationRuleRead{})
}

// AwaitAutomationRuleVersion reads until the listed rule is at least minVersion.
// The list can return the pre-write row, which is not a 404, while ClickHouse lags
// the Postgres update. That row's version is older than the write we just made.
func (c *Client) AwaitAutomationRuleVersion(ctx context.Context, id string, minVersion int32) (*AutomationRule, error) {
	return c.readAutomationRule(ctx, id, automationRuleRead{minVersion: minVersion})
}

// AwaitAutomationRuleDeleted returns when the list no longer contains id.
// Delete removes the Postgres row immediately; ClickHouse keeps serving it until the lag catches up.
func (c *Client) AwaitAutomationRuleDeleted(ctx context.Context, id string) error {
	_, err := c.readAutomationRule(ctx, id, automationRuleRead{untilGone: true})
	return err
}

// AwaitNoAutomationRuleNamed is the destroy check's view of the same lag: the
// rule keeps its name in the list for a short time after delete.
func (c *Client) AwaitNoAutomationRuleNamed(ctx context.Context, name string) error {
	deadline := pollDeadline(ctx, automationRuleSettleWait)
	var attempt int
	var lastErr error
	for {
		rules, err := c.automationRulesByFilter(ctx, "name eq "+scimQuote(name))
		switch {
		case err == nil && !slices.ContainsFunc(rules, func(rule AutomationRule) bool { return rule.Name == name }):
			// A filter the API ignores still returns other rules. Only this name counts.
			return nil
		case err != nil:
			lastErr = err
		default:
			lastErr = errAutomationRuleStillExists(name)
		}
		wait := c.automationRuleNotFoundWait(attempt, deadline)
		if wait <= 0 {
			return lastErr
		}
		attempt++
		if err := c.sleepAutomationRuleRetry(ctx, wait); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
	}
}

type automationRuleRead struct {
	minVersion int32
	untilGone  bool
}

func (c *Client) readAutomationRule(ctx context.Context, id string, want automationRuleRead) (*AutomationRule, error) {
	window := automationRuleVisibilityWait
	if want.untilGone {
		// A deleted row can outlive the read window.
		window = automationRuleSettleWait
	}
	deadline := pollDeadline(ctx, window)
	var attempt int
	var last *AutomationRule
	var lastErr error
	for {
		rule, err := c.fetchAutomationRuleByID(ctx, id)
		if err != nil && !IsNotFound(err) {
			return nil, err
		}
		if automationRuleReadSettled(rule, err, want) {
			if want.untilGone {
				return nil, nil
			}
			return rule, nil
		}
		last, lastErr = rule, err
		wait := c.automationRuleNotFoundWait(attempt, deadline)
		if wait <= 0 {
			return nil, automationRuleReadTimeout(id, last, lastErr, want)
		}
		attempt++
		if err := c.sleepAutomationRuleRetry(ctx, wait); err != nil {
			return nil, err
		}
	}
}

func automationRuleReadSettled(rule *AutomationRule, err error, want automationRuleRead) bool {
	if want.untilGone {
		return IsNotFound(err)
	}
	if err != nil || rule == nil {
		return false
	}
	return want.minVersion <= 0 || rule.Version >= want.minVersion
}

func errAutomationRuleStillExists(key string) error {
	return fmt.Errorf("automation rule %q still exists after destroy", key)
}

func automationRuleReadTimeout(id string, rule *AutomationRule, err error, want automationRuleRead) error {
	if want.untilGone {
		return errAutomationRuleStillExists(id)
	}
	if rule != nil && want.minVersion > 0 && rule.Version < want.minVersion {
		return fmt.Errorf("automation rule %q is still at version %d, want at least %d", id, rule.Version, want.minVersion)
	}
	if err != nil {
		return err
	}
	return &NotFoundError{Message: fmt.Sprintf("automation rule with id %q not found", id)}
}

func (c *Client) sleepAutomationRuleRetry(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

func (c *Client) fetchAutomationRuleByID(ctx context.Context, id string) (*AutomationRule, error) {
	params := url.Values{}
	// ListRequest.filters is field 5. Connect binds the query parameter `filters`
	// and ignores `filter`, so the singular name returns every rule and the id
	// lookup looks empty.
	params.Set("filters", "id eq "+scimQuote(id))
	var resp listAutomationRulesResponse
	if err := c.do(ctx, http.MethodGet, "/automation-rules/list?"+params.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	if len(resp.AutomationRules) == 0 || resp.AutomationRules[0].ID != id {
		return nil, &NotFoundError{Message: fmt.Sprintf("automation rule with id %q not found", id)}
	}
	return &resp.AutomationRules[0], nil
}

func (c *Client) automationRulesByFilter(ctx context.Context, filter string) ([]AutomationRule, error) {
	params := url.Values{}
	params.Set("filters", filter)
	var resp listAutomationRulesResponse
	if err := c.do(ctx, http.MethodGet, "/automation-rules/list?"+params.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return resp.AutomationRules, nil
}

// automationRuleNotFoundWait is the delay before another list. A zero backoff,
// which the unit tests install, returns immediately so a real miss does not spin.
// The wait never runs past the visibility budget.
func (c *Client) automationRuleNotFoundWait(attempt int, deadline time.Time) time.Duration {
	if c.backoff == nil {
		return 0
	}
	wait := c.backoff(attempt + 1)
	remaining := time.Until(deadline)
	if wait <= 0 || remaining <= 0 {
		return 0
	}
	return min(wait, remaining)
}

func (c *Client) UpdateAutomationRule(ctx context.Context, req *UpdateAutomationRuleRequest) (*AutomationRule, error) {
	var resp AutomationRuleResponse
	// The update reads ClickHouse. A rule created a moment ago can 404 until that
	// replica catches up, so a not-found is retried for the settle window.
	err := c.retryNotFound(ctx, func() error {
		resp = AutomationRuleResponse{}
		return c.do(ctx, http.MethodPut, "/automation-rules/update", req, &resp)
	})
	if err != nil {
		return nil, err
	}
	if resp.AutomationRule.ID == "" {
		return nil, errors.New("update automation rule returned no id")
	}
	return &resp.AutomationRule, nil
}

func (c *Client) SetAutomationRuleState(ctx context.Context, req SetAutomationRuleStateRequest) (*AutomationRule, error) {
	var resp AutomationRuleResponse
	err := c.retryNotFound(ctx, func() error {
		resp = AutomationRuleResponse{}
		return c.do(ctx, http.MethodPut, "/automation-rules/"+url.PathEscape(req.ID)+"/state", req, &resp)
	})
	if err != nil {
		return nil, err
	}
	if resp.AutomationRule.ID == "" {
		return nil, errors.New("set automation rule state returned no id")
	}
	return &resp.AutomationRule, nil
}

func (c *Client) DeleteAutomationRule(ctx context.Context, id string) error {
	// A 2xx delete is done here. AwaitAutomationRuleDeleted waits for the list.
	// Resend DELETE only when it 404s while the list still has the row: the
	// replica has not shown the write yet.
	return c.pollUntil(ctx, automationRuleSettleWait, func() (bool, error) {
		err := c.do(ctx, http.MethodDelete, "/automation-rules/"+url.PathEscape(id), nil, nil)
		if err == nil || !IsNotFound(err) {
			return true, err
		}
		if _, getErr := c.fetchAutomationRuleByID(ctx, id); IsNotFound(getErr) {
			return true, err
		} else if getErr != nil {
			return true, getErr
		}
		// Still listed. pollUntil returns this, not the 404, when the window runs out,
		// so callers that ignore NotFound do not skip a rule that was never deleted.
		return false, errAutomationRuleStillExists(id)
	})
}

// retryNotFound runs op again when it returns NotFound, until the settle window
// is spent. A zero backoff, which the unit tests install, tries once.
func (c *Client) retryNotFound(ctx context.Context, op func() error) error {
	return c.pollUntil(ctx, automationRuleSettleWait, func() (bool, error) {
		err := op()
		return !IsNotFound(err), err
	})
}

// pollUntil calls step until it is done, the window or an earlier context
// deadline runs out, or ctx is canceled. The same wait is used by every
// automation-rule poll.
func (c *Client) pollUntil(ctx context.Context, window time.Duration, step func() (bool, error)) error {
	deadline := pollDeadline(ctx, window)
	var attempt int
	for {
		done, err := step()
		if done || err == nil {
			return err
		}
		wait := c.automationRuleNotFoundWait(attempt, deadline)
		if wait <= 0 {
			return err
		}
		attempt++
		if sleepErr := c.sleepAutomationRuleRetry(ctx, wait); sleepErr != nil {
			return sleepErr
		}
	}
}

func pollDeadline(ctx context.Context, window time.Duration) time.Time {
	deadline := time.Now().Add(window)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		return d
	}
	return deadline
}

func (c *Client) ListAllAutomationRules(ctx context.Context) ([]AutomationRule, error) {
	return paginateList[AutomationRule](ctx, c, "/automation-rules/list", func(r json.RawMessage) ([]AutomationRule, int64, error) {
		var resp listAutomationRulesResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.AutomationRules, total, nil
	})
}

func (c *Client) ListAllExclusions(ctx context.Context) ([]ThreatDetectionExclusion, error) {
	return paginateList[ThreatDetectionExclusion](ctx, c, "/exclusions/list", func(r json.RawMessage) ([]ThreatDetectionExclusion, int64, error) {
		var resp listThreatDetectionExclusionsResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.Exclusions, total, nil
	})
}

func (c *Client) CreateApiKey(ctx context.Context, req CreateApiKeyRequest) (*CreateApiKeyResponse, error) {
	var resp CreateApiKeyResponse
	if err := c.do(ctx, http.MethodPost, "/api-keys/create", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *Client) GetApiKeyByID(ctx context.Context, id string) (*ApiKey, error) {
	var resp listApiKeysResponse
	if err := c.do(ctx, http.MethodGet, "/api-keys/list", nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Keys {
		if resp.Keys[i].ID == id {
			return &resp.Keys[i], nil
		}
	}
	return nil, &NotFoundError{Message: fmt.Sprintf("API key with id %q not found", id)}
}

func (c *Client) UpdateApiKey(ctx context.Context, req *UpdateApiKeyRequest) (*ApiKey, error) {
	var resp UpdateApiKeyResponse
	if err := c.do(ctx, http.MethodPut, "/api-keys/update", req, &resp); err != nil {
		return nil, err
	}
	return &resp.Key, nil
}

func (c *Client) DeleteApiKey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api-keys/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListAllApiKeys(ctx context.Context) ([]ApiKey, error) {
	var resp listApiKeysResponse
	if err := c.do(ctx, http.MethodGet, "/api-keys/list", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Keys, nil
}

func (c *Client) ListAllPolicies(ctx context.Context) ([]ThreatDetectionPolicy, error) {
	return paginateList[ThreatDetectionPolicy](ctx, c, "/policies/list", func(r json.RawMessage) ([]ThreatDetectionPolicy, int64, error) {
		var resp listThreatDetectionPoliciesResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.Policies, total, nil
	})
}

func (c *Client) ListAllIntegrations(ctx context.Context) ([]Integration, error) {
	return paginateList[Integration](ctx, c, "/integrations/list", func(r json.RawMessage) ([]Integration, int64, error) {
		var resp listIntegrationsResponse
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, err
		}
		total, err := resp.TotalResults.Int64()
		if err != nil {
			return nil, 0, fmt.Errorf("parse totalResults %q: %w", resp.TotalResults, err)
		}
		return resp.Integrations, total, nil
	})
}

func paginateList[T any](
	ctx context.Context,
	c *Client,
	basePath string,
	unmarshal func(json.RawMessage) ([]T, int64, error),
) ([]T, error) {
	pageSize := c.effectivePageSize()
	var all []T
	startIndex := int64(1)

	base, err := url.Parse(basePath)
	if err != nil {
		return nil, fmt.Errorf("paginateList: invalid basePath %q: %w", basePath, err)
	}

	for {
		params := base.Query()
		params.Set("count", fmt.Sprintf("%d", pageSize))
		params.Set("startIndex", fmt.Sprintf("%d", startIndex))
		base.RawQuery = params.Encode()

		var raw json.RawMessage
		if err := c.do(ctx, http.MethodGet, base.String(), nil, &raw); err != nil {
			return nil, err
		}

		items, total, err := unmarshal(raw)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)

		if int64(len(all)) >= total || len(items) == 0 {
			break
		}
		startIndex += int64(len(items))
	}
	return all, nil
}
