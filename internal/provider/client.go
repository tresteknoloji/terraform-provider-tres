package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client - Tres Cloud REST API (Bearer token). Success responses use a resource-named envelope
// (`{"server": {...}}`), errors use `{"error": {"code", "message", "details"}}`.
//
// Rate limiting: a 429 is retried after the server's `Retry-After` (bounded); for idempotent methods
// (GET/PUT/DELETE) 502/503/504 and network errors are retried with exponential backoff as well. A POST
// is only retried on 429 - the API rejects a throttled request before it is processed, so a retry
// cannot create a duplicate.
//
// Busy resources: a 409 whose error code ends in `_busy` (`volume_busy`, `network_busy`) means the
// resource is in the middle of another operation and the request was NOT applied. Any method is
// retried after `Retry-After` until MaxBusyWait is used up (or ctx ends); these retries do not count
// against MaxRetries.
type Client struct {
	Endpoint  string
	Token     string
	UserAgent string
	HTTP      *http.Client

	// MaxRetries - retries after the first attempt (0 disables retrying).
	MaxRetries int
	// MaxRetryWait - upper bound for a single wait (Retry-After or backoff).
	MaxRetryWait time.Duration
	// MaxBusyWait: total time spent waiting on `*_busy` answers before giving up (0 disables it).
	MaxBusyWait time.Duration

	sleep func(ctx context.Context, d time.Duration) error // replaceable in tests
}

func NewClient(endpoint, token string) *Client {
	return &Client{
		Endpoint:     strings.TrimRight(endpoint, "/"),
		Token:        token,
		UserAgent:    "terraform-provider-tres",
		HTTP:         &http.Client{Timeout: 90 * time.Second},
		MaxRetries:   5,
		MaxRetryWait: 60 * time.Second,
		MaxBusyWait:  10 * time.Minute,
		sleep:        sleepCtx,
	}
}

// APIError - a non-2xx API response. Use IsNotFound / IsConflict / ErrorCode instead of matching strings.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Details    json.RawMessage
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%s, http %d)", msg, e.Code, e.StatusCode)
	}
	return fmt.Sprintf("%s (http %d)", msg, e.StatusCode)
}

// IsNotFound - true only when the API answered 404 (the object really is gone). Network errors,
// 5xx, 401/403 and so on are NOT "not found": a Read must surface them instead of dropping state.
func IsNotFound(err error) bool { return statusOf(err) == http.StatusNotFound }

// IsConflict - true when the API answered 409.
func IsConflict(err error) bool { return statusOf(err) == http.StatusConflict }

// ErrorCode - the machine-readable `error.code` of an API error ("" for other errors).
func ErrorCode(err error) string {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func statusOf(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.StatusCode
	}
	return 0
}

func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) Post(ctx context.Context, path string, in, out any) error {
	return c.do(ctx, http.MethodPost, path, in, out)
}

func (c *Client) Put(ctx context.Context, path string, in, out any) error {
	return c.do(ctx, http.MethodPut, path, in, out)
}

func (c *Client) Delete(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// GetRaw - returns the body as text (non-JSON endpoints, e.g. a kubeconfig served as application/yaml).
func (c *Client) GetRaw(ctx context.Context, path string) (string, error) {
	data, err := c.request(ctx, http.MethodGet, path, nil, "*/*")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// do - sends a JSON request; out (if non-nil) receives the decoded success body.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}

	data, err := c.request(ctx, method, path, payload, "application/json")
	if err != nil {
		return err
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("could not decode the API response: %w", err)
		}
	}
	return nil
}

// request - one logical request with the retry policy described on Client.
func (c *Client) request(ctx context.Context, method, path string, payload []byte, accept string) ([]byte, error) {
	idempotent := method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete || method == http.MethodHead

	retries := 0                 // network errors, 429 and 5xx (bounded by MaxRetries)
	var busyWaited time.Duration // `*_busy` answers (bounded by MaxBusyWait)
	for {
		status, header, data, err := c.send(ctx, method, path, payload, accept)
		canRetry := retries < c.MaxRetries && ctx.Err() == nil

		if err != nil {
			if idempotent && canRetry {
				if werr := c.wait(ctx, c.backoff(retries)); werr != nil {
					return nil, err
				}
				retries++
				continue
			}
			return nil, err
		}

		if status == http.StatusConflict {
			if apiErr := parseAPIError(status, data); IsBusyCode(apiErr.Code) {
				delay := c.busyDelay(header)
				if ctx.Err() != nil || busyWaited+delay > c.MaxBusyWait {
					return nil, apiErr
				}
				if werr := c.wait(ctx, delay); werr != nil {
					return nil, apiErr
				}
				busyWaited += delay
				continue
			}
		}

		if canRetry && retryableStatus(status, idempotent) {
			delay := c.backoff(retries)
			if ra, ok := parseRetryAfter(header.Get("Retry-After"), time.Now()); ok {
				delay = ra
			}
			if delay > c.MaxRetryWait {
				delay = c.MaxRetryWait
			}
			if werr := c.wait(ctx, delay); werr != nil {
				return nil, parseAPIError(status, data)
			}
			retries++
			continue
		}

		if status >= 400 {
			return nil, parseAPIError(status, data)
		}
		return data, nil
	}
}

func (c *Client) send(ctx context.Context, method, path string, payload []byte, accept string) (int, http.Header, []byte, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint+path, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", accept)
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()

	data, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	return res.StatusCode, res.Header, data, nil
}

func retryableStatus(status int, idempotent bool) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if !idempotent {
		return false
	}
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// IsBusyCode: the API's "resource is busy, the request was not applied, send it again" codes.
func IsBusyCode(code string) bool { return strings.HasSuffix(code, "_busy") }

// busyRetryDefault: wait between busy retries when the API sends no Retry-After.
const busyRetryDefault = 5 * time.Second

// busyDelay: the API's Retry-After (default 5s), at least 1s and at most MaxRetryWait.
func (c *Client) busyDelay(header http.Header) time.Duration {
	delay := busyRetryDefault
	if ra, ok := parseRetryAfter(header.Get("Retry-After"), time.Now()); ok {
		delay = ra
	}
	if delay > c.MaxRetryWait {
		delay = c.MaxRetryWait
	}
	if delay < time.Second {
		delay = time.Second
	}
	return delay
}

// backoff - 1s, 2s, 4s, … capped by MaxRetryWait.
func (c *Client) backoff(attempt int) time.Duration {
	d := time.Second << uint(attempt)
	if d <= 0 || d > c.MaxRetryWait {
		return c.MaxRetryWait
	}
	return d
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if c.sleep == nil {
		return sleepCtx(ctx, d)
	}
	return c.sleep(ctx, d)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// parseRetryAfter - `Retry-After` as delta-seconds or an HTTP date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// parseAPIError - decodes the error envelope; falls back to a plain `{"message": ...}` body
// and finally to a short excerpt of a non-JSON body (proxy error pages are not dumped).
func parseAPIError(status int, data []byte) *APIError {
	ae := &APIError{StatusCode: status}

	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(data, &env) == nil {
		var inner struct {
			Code    string          `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		}
		var asString string
		switch {
		case len(env.Error) > 0 && json.Unmarshal(env.Error, &inner) == nil && (inner.Code != "" || inner.Message != ""):
			ae.Code, ae.Message, ae.Details = inner.Code, inner.Message, inner.Details
		case len(env.Error) > 0 && json.Unmarshal(env.Error, &asString) == nil:
			ae.Code = asString
			ae.Message = env.Message
		default:
			ae.Message = env.Message
		}
		return ae
	}

	text := strings.TrimSpace(string(data))
	if text != "" && !strings.HasPrefix(text, "<") {
		ae.Message = truncate(strings.Join(strings.Fields(text), " "), 200)
	}
	return ae
}
