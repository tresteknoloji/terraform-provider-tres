package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestClient — a client against a test handler; waits are recorded instead of slept.
func newTestClient(t *testing.T, h http.HandlerFunc) (*Client, *[]time.Duration, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL+"/v1/", "tok")
	waits := &[]time.Duration{}
	c.sleep = func(ctx context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		return ctx.Err()
	}
	return c, waits, &hits
}

func TestClientRetriesTooManyRequestsWithRetryAfter(t *testing.T) {
	var n int32
	c, waits, hits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"Too many requests."}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	var out struct {
		OK bool `json:"ok"`
	}
	// A POST is retried on 429 too: the request was rejected before it was processed.
	if err := c.Post(context.Background(), "/servers", map[string]any{"name": "a"}, &out); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *hits != 2 || !out.OK {
		t.Fatalf("hits = %d, ok = %v; want 2 requests and the second response", *hits, out.OK)
	}
	if len(*waits) != 1 || (*waits)[0] != 7*time.Second {
		t.Fatalf("waits = %v, want [7s] (Retry-After)", *waits)
	}
}

func TestClientCapsRetryAfter(t *testing.T) {
	var n int32
	c, waits, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := c.Get(context.Background(), "/servers", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(*waits) != 1 || (*waits)[0] != c.MaxRetryWait {
		t.Fatalf("waits = %v, want [%s]", *waits, c.MaxRetryWait)
	}
}

func TestClientRetryAfterHTTPDate(t *testing.T) {
	var n int32
	c, waits, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := c.Get(context.Background(), "/servers", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(*waits) != 1 || (*waits)[0] <= 0 || (*waits)[0] > 5*time.Second {
		t.Fatalf("waits = %v, want one wait in (0, 5s]", *waits)
	}
}

func TestClientGivesUpAfterMaxRetries(t *testing.T) {
	c, waits, hits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"Too many requests."}}`))
	})
	c.MaxRetries = 2
	err := c.Get(context.Background(), "/servers", nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusTooManyRequests || ae.Code != "rate_limited" {
		t.Fatalf("err = %v, want the 429 API error", err)
	}
	if *hits != 3 || len(*waits) != 2 {
		t.Fatalf("hits = %d, waits = %v; want 3 requests and 2 waits", *hits, *waits)
	}
	// Without Retry-After: exponential backoff.
	if (*waits)[0] != time.Second || (*waits)[1] != 2*time.Second {
		t.Fatalf("waits = %v, want [1s 2s]", *waits)
	}
}

func TestClientRetriesUnavailableOnlyForIdempotentRequests(t *testing.T) {
	var n int32
	get, _, getHits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := get.Get(context.Background(), "/servers", nil); err != nil {
		t.Fatalf("GET: unexpected error: %v", err)
	}
	if *getHits != 2 {
		t.Fatalf("GET hits = %d, want 2 (retried after 503)", *getHits)
	}

	post, waits, postHits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	err := post.Post(context.Background(), "/servers", map[string]any{}, nil)
	if statusOf(err) != http.StatusServiceUnavailable {
		t.Fatalf("POST err = %v, want http 503", err)
	}
	if *postHits != 1 || len(*waits) != 0 {
		t.Fatalf("POST hits = %d, waits = %v; a POST must not be repeated after 503 (it may have been processed)", *postHits, *waits)
	}
}

func TestClientDoesNotRetrySuspendedServer(t *testing.T) {
	c, waits, hits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"server_suspended","message":"This server is suspended. Contact support."}}`))
	})
	for _, call := range []func() error{
		func() error { return c.Put(context.Background(), "/servers/x", map[string]any{"name": "b"}, nil) },
		func() error { return c.Delete(context.Background(), "/servers/x") },
	} {
		err := call()
		if ErrorCode(err) != "server_suspended" || statusOf(err) != http.StatusForbidden {
			t.Fatalf("err = %v, want 403 server_suspended", err)
		}
		if !strings.Contains(err.Error(), "This server is suspended. Contact support.") {
			t.Fatalf("err = %q, want the API message", err.Error())
		}
	}
	if *hits != 2 || len(*waits) != 0 {
		t.Fatalf("hits = %d, waits = %v; 403 must not be retried", *hits, *waits)
	}
}

func TestClientNotFoundIsTyped(t *testing.T) {
	c, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found"}}`))
	})
	err := c.Get(context.Background(), "/projects/99", nil)
	if !IsNotFound(err) || IsConflict(err) || ErrorCode(err) != "not_found" {
		t.Fatalf("err = %v, want a typed 404", err)
	}
	if got, want := err.Error(), "Not Found (not_found, http 404)"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if ignoreNotFound(err) != nil {
		t.Fatal("ignoreNotFound must swallow a 404")
	}
	if IsNotFound(errors.New("boom")) || ignoreNotFound(errors.New("boom")) == nil {
		t.Fatal("a plain error is not a 404")
	}
}

func TestParseAPIErrorShapes(t *testing.T) {
	long := strings.Repeat("ğ", 300)
	cases := []struct {
		name, body          string
		status              int
		wantCode, wantMsg   string
		wantDetailsContains string
	}{
		{"envelope", `{"error":{"code":"invalid_target","message":"Target server not found.","details":{"target":["bad"]}}}`, 422, "invalid_target", "Target server not found.", `"target"`},
		{"code only", `{"error":{"code":"not_found"}}`, 404, "not_found", "", ""},
		{"error string", `{"error":"conflict","message":"In use."}`, 409, "conflict", "In use.", ""},
		{"laravel message", `{"message":"Server Error"}`, 500, "", "Server Error", ""},
		{"html", `<!DOCTYPE html><html><body>Bad gateway</body></html>`, 502, "", "", ""},
		{"text", "upstream\n  timed   out", 504, "", "upstream timed out", ""},
		{"long text", long, 500, "", strings.Repeat("ğ", 200) + "…", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ae := parseAPIError(tc.status, []byte(tc.body))
			if ae.StatusCode != tc.status || ae.Code != tc.wantCode || ae.Message != tc.wantMsg {
				t.Fatalf("got status=%d code=%q message=%q, want %d %q %q", ae.StatusCode, ae.Code, ae.Message, tc.status, tc.wantCode, tc.wantMsg)
			}
			if tc.wantDetailsContains != "" && !strings.Contains(string(ae.Details), tc.wantDetailsContains) {
				t.Fatalf("details = %s, want %s", ae.Details, tc.wantDetailsContains)
			}
			if ae.Error() == "" {
				t.Fatal("Error() must never be empty")
			}
		})
	}
}

func TestClientSendsHeaders(t *testing.T) {
	c, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/v1/servers":
			t.Errorf("path = %q, want /v1/servers (the endpoint's trailing slash is trimmed)", r.URL.Path)
		case r.Header.Get("Authorization") != "Bearer tok":
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		case r.Header.Get("Accept") != "application/json":
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		case r.Header.Get("Content-Type") != "application/json":
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		case r.Header.Get("User-Agent") != "terraform-provider-tres/1.2.3":
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		_, _ = w.Write([]byte(`{}`))
	})
	c.UserAgent = "terraform-provider-tres/1.2.3"
	if err := c.Post(context.Background(), "/servers", map[string]any{"name": "a"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestClientStopsWaitingWhenCancelled(t *testing.T) {
	c, _, hits := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithCancel(context.Background())
	c.sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
	err := c.Get(ctx, "/servers", nil)
	if statusOf(err) != http.StatusTooManyRequests || *hits != 1 {
		t.Fatalf("err = %v, hits = %d; want the 429 after one request", err, *hits)
	}
}

// busyHandler: answers 409 <code> the first `busy` times (with Retry-After if set), then 200.
func busyHandler(n *int32, busy int32, code, retryAfter string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(n, 1) <= busy {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"Blok depolama şu an başka bir işlemde.","details":{"retry_after":5}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

func TestClientRetriesBusyAnswersForAnyMethod(t *testing.T) {
	var n int32
	c, waits, hits := newTestClient(t, busyHandler(&n, 2, "volume_busy", "3"))
	c.MaxRetries = 0 // busy retries have their own budget

	// A POST is retried: a `*_busy` answer means the request was not applied.
	if err := c.Post(context.Background(), "/volumes/v1/actions/attach", map[string]any{"server": "s1"}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *hits != 3 {
		t.Fatalf("hits = %d, want 3 (two busy answers, then success)", *hits)
	}
	if len(*waits) != 2 || (*waits)[0] != 3*time.Second || (*waits)[1] != 3*time.Second {
		t.Fatalf("waits = %v, want [3s 3s] (Retry-After)", *waits)
	}
}

func TestClientBusyWithoutRetryAfterWaitsFiveSeconds(t *testing.T) {
	var n int32
	c, waits, _ := newTestClient(t, busyHandler(&n, 1, "network_busy", ""))
	if err := c.Post(context.Background(), "/networks/n1/actions/attach", map[string]any{"server_id": "s1"}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(*waits) != 1 || (*waits)[0] != 5*time.Second {
		t.Fatalf("waits = %v, want [5s]", *waits)
	}
}

func TestClientDoesNotRetryOtherConflicts(t *testing.T) {
	var n int32
	c, waits, hits := newTestClient(t, busyHandler(&n, 5, "already_attached", "1"))
	err := c.Post(context.Background(), "/networks/n1/actions/attach", map[string]any{"server_id": "s1"}, nil)
	if !IsConflict(err) || ErrorCode(err) != "already_attached" {
		t.Fatalf("err = %v, want 409 already_attached", err)
	}
	if *hits != 1 || len(*waits) != 0 {
		t.Fatalf("hits = %d, waits = %v; want a single request", *hits, *waits)
	}
}

func TestClientGivesUpWhenTheBusyBudgetIsUsed(t *testing.T) {
	var n int32
	c, waits, _ := newTestClient(t, busyHandler(&n, 1000, "volume_busy", "5"))
	c.MaxBusyWait = 12 * time.Second

	err := c.Post(context.Background(), "/volumes/v1/actions/detach", nil, nil)
	if ErrorCode(err) != "volume_busy" {
		t.Fatalf("err = %v, want volume_busy after the budget", err)
	}
	if len(*waits) != 2 {
		t.Fatalf("waits = %v, want two 5s waits within a 12s budget", *waits)
	}
	if !strings.Contains(err.Error(), "başka bir işlemde") {
		t.Fatalf("err = %q, want the API message", err.Error())
	}
}

func TestClientStopsBusyRetriesWhenTheContextEnds(t *testing.T) {
	var n int32
	c, _, hits := newTestClient(t, busyHandler(&n, 1000, "volume_busy", "1"))
	ctx, cancel := context.WithCancel(context.Background())
	c.sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }

	if err := c.Post(ctx, "/volumes/v1/actions/attach", nil, nil); ErrorCode(err) != "volume_busy" {
		t.Fatalf("err = %v, want the busy error once the context ends", err)
	}
	if *hits != 1 {
		t.Fatalf("hits = %d, want 1", *hits)
	}
}
