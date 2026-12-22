package provider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func TestClientRetriesRateLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "0")
			apiErr(w, 429, "rate_limited", "Hız sınırı aşıldı")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "t")
	var out struct{ OK bool }
	if err := c.Post("/x", map[string]any{"a": 1}, &out); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !out.OK || calls != 3 {
		t.Fatalf("ok=%v calls=%d, want ok after 3 calls", out.OK, calls)
	}
}

func TestClientGivesUpOnPersistentRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiErr(w, 429, "rate_limited", "Hız sınırı aşıldı")
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "t")
	c.MaxRetries, c.RetryWait = 2, time.Millisecond
	err := c.Get("/x", nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != 429 {
		t.Fatalf("want APIError 429, got %v", err)
	}
}

func TestIsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing":
			apiErr(w, 404, "not_found", "Bulunamadı")
		default:
			w.WriteHeader(502)
			_, _ = w.Write([]byte("bad gateway"))
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "t")
	if err := c.Get("/missing", nil); !IsNotFound(err) || err.Error() != "Bulunamadı (not_found, http 404)" {
		t.Fatalf("404: got %v", err)
	}
	if err := c.Get("/broken", nil); IsNotFound(err) || err.Error() != "bad gateway (, http 502)" {
		t.Fatalf("502: got %v", err)
	}
}
