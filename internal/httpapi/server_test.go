package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neyoshiiuem/go-shortlink/internal/ratelimit"
	"github.com/neyoshiiuem/go-shortlink/internal/store"
)

var fixedNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newTestServer(t *testing.T) (*Server, *store.Memory) {
	t.Helper()
	st := store.NewMemory(0)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(Options{Store: st, BaseURL: "https://sho.rt/", Now: func() time.Time { return fixedNow }})
	return srv, st
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestCreateLink(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantErr    string // substring of the error message
		check      func(t *testing.T, r linkResponse)
	}{
		{
			name: "generated code", body: `{"url":"https://example.com/a?b=c"}`, wantStatus: http.StatusCreated,
			check: func(t *testing.T, r linkResponse) {
				if len(r.Code) != generatedLen {
					t.Errorf("code %q has length %d, want %d", r.Code, len(r.Code), generatedLen)
				}
				if r.ShortURL != "https://sho.rt/"+r.Code {
					t.Errorf("short_url = %q", r.ShortURL)
				}
				if r.URL != "https://example.com/a?b=c" || r.ExpiresAt != nil || !r.CreatedAt.Equal(fixedNow) {
					t.Errorf("unexpected response %+v", r)
				}
			},
		},
		{
			name: "custom code with ttl", body: `{"url":"http://example.com","custom_code":"my-link_1","ttl_seconds":60}`,
			wantStatus: http.StatusCreated,
			check: func(t *testing.T, r linkResponse) {
				if r.Code != "my-link_1" {
					t.Errorf("code = %q", r.Code)
				}
				if r.ExpiresAt == nil || !r.ExpiresAt.Equal(fixedNow.Add(time.Minute)) {
					t.Errorf("expires_at = %v", r.ExpiresAt)
				}
			},
		},
		{name: "missing url", body: `{}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "url is required"},
		{name: "ftp scheme", body: `{"url":"ftp://example.com"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "http or https"},
		{name: "javascript scheme", body: `{"url":"javascript:alert(1)"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "http or https"},
		{name: "relative url", body: `{"url":"/just/a/path"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "http or https"},
		{name: "no host", body: `{"url":"https://"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "host"},
		{name: "credentials", body: `{"url":"https://u:p@example.com"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "credentials"},
		{name: "too long", body: `{"url":"https://example.com/` + strings.Repeat("a", maxURLLength) + `"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "at most"},
		{name: "negative ttl", body: `{"url":"https://example.com","ttl_seconds":-1}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "ttl_seconds"},
		{name: "huge ttl", body: `{"url":"https://example.com","ttl_seconds":9223372036854775807}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "ttl_seconds"},
		{name: "short custom code", body: `{"url":"https://example.com","custom_code":"ab"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "custom_code"},
		{name: "bad custom code chars", body: `{"url":"https://example.com","custom_code":"a/b/c"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "custom_code"},
		{name: "reserved custom code", body: `{"url":"https://example.com","custom_code":"API"}`, wantStatus: http.StatusUnprocessableEntity, wantErr: "reserved"},
		{name: "empty body", body: ``, wantStatus: http.StatusBadRequest, wantErr: "empty"},
		{name: "malformed json", body: `{"url":`, wantStatus: http.StatusBadRequest, wantErr: "invalid JSON"},
		{name: "unknown field", body: `{"url":"https://example.com","foo":1}`, wantStatus: http.StatusBadRequest, wantErr: "unknown field"},
		{name: "trailing data", body: `{"url":"https://example.com"}{}`, wantStatus: http.StatusBadRequest, wantErr: "single JSON object"},
		{name: "oversized body", body: `{"url":"https://example.com/` + strings.Repeat("a", maxBodyBytes) + `"}`, wantStatus: http.StatusBadRequest, wantErr: "at most"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newTestServer(t)
			rec := do(t, srv, http.MethodPost, "/api/links", tt.body)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			if tt.wantErr != "" {
				got := decode[map[string]string](t, rec)["error"]
				if !strings.Contains(got, tt.wantErr) {
					t.Errorf("error = %q, want substring %q", got, tt.wantErr)
				}
			}
			if tt.check != nil {
				resp := decode[linkResponse](t, rec)
				if loc := rec.Header().Get("Location"); loc != "/api/links/"+resp.Code {
					t.Errorf("Location = %q", loc)
				}
				tt.check(t, resp)
			}
		})
	}
}

func TestCreateDuplicateCustomCode(t *testing.T) {
	srv, _ := newTestServer(t)
	body := `{"url":"https://example.com","custom_code":"taken"}`
	if rec := do(t, srv, http.MethodPost, "/api/links", body); rec.Code != http.StatusCreated {
		t.Fatalf("first create: %d %s", rec.Code, rec.Body)
	}
	rec := do(t, srv, http.MethodPost, "/api/links", `{"url":"https://other.example","custom_code":"taken"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestRedirectAndStats(t *testing.T) {
	srv, _ := newTestServer(t)
	if rec := do(t, srv, http.MethodPost, "/api/links", `{"url":"https://example.com/target","custom_code":"docs"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}

	for range 3 {
		rec := do(t, srv, http.MethodGet, "/docs", "")
		if rec.Code != http.StatusFound {
			t.Fatalf("redirect status = %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "https://example.com/target" {
			t.Fatalf("Location = %q", loc)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("Cache-Control = %q", cc)
		}
	}

	rec := do(t, srv, http.MethodGet, "/api/links/docs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("stats status = %d", rec.Code)
	}
	if got := decode[linkResponse](t, rec); got.Hits != 3 || got.URL != "https://example.com/target" {
		t.Fatalf("stats = %+v", got)
	}

	// Reading stats must not count as a hit.
	if got := decode[linkResponse](t, do(t, srv, http.MethodGet, "/api/links/docs", "")); got.Hits != 3 {
		t.Fatalf("hits after stats = %d, want 3", got.Hits)
	}
}

func TestNotFoundAndMethods(t *testing.T) {
	srv, _ := newTestServer(t)
	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodGet, "/api/links/nope", http.StatusNotFound},
		{http.MethodDelete, "/api/links/x", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/links", http.StatusMethodNotAllowed},
		{http.MethodGet, "/a/b", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			if rec := do(t, srv, tt.method, tt.path, ""); rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestExpiredLink(t *testing.T) {
	now := fixedNow
	st := store.NewMemory(0, store.WithClock(func() time.Time { return now }))
	defer st.Close()
	srv := New(Options{Store: st, BaseURL: "https://sho.rt", Now: func() time.Time { return now }})

	if rec := do(t, srv, http.MethodPost, "/api/links", `{"url":"https://example.com","custom_code":"brief","ttl_seconds":10}`); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, srv, http.MethodGet, "/brief", ""); rec.Code != http.StatusFound {
		t.Fatalf("before expiry: %d", rec.Code)
	}
	now = now.Add(10 * time.Second)
	for _, path := range []string{"/brief", "/api/links/brief"} {
		if rec := do(t, srv, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s after expiry: %d, want 404", path, rec.Code)
		}
	}
	// The code becomes available again.
	if rec := do(t, srv, http.MethodPost, "/api/links", `{"url":"https://example.com","custom_code":"brief"}`); rec.Code != http.StatusCreated {
		t.Fatalf("reuse after expiry: %d %s", rec.Code, rec.Body)
	}
}

type failingStore struct{ store.Store }

func (failingStore) Get(context.Context, string) (store.Link, error) {
	return store.Link{}, errors.New("backend down")
}
func (failingStore) Ping(context.Context) error { return errors.New("backend down") }

func TestStoreFailures(t *testing.T) {
	srv := New(Options{Store: failingStore{}, BaseURL: "https://sho.rt"})
	rec := do(t, srv, http.MethodGet, "/api/links/abc", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("stats status = %d, want 500", rec.Code)
	}
	if msg := decode[map[string]string](t, rec)["error"]; strings.Contains(msg, "backend") {
		t.Fatalf("internal error leaked to client: %q", msg)
	}
	if rec := do(t, srv, http.MethodGet, "/healthz", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("healthz status = %d, want 503", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(t, srv, http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusOK || decode[map[string]string](t, rec)["status"] != "ok" {
		t.Fatalf("healthz = %d %s", rec.Code, rec.Body)
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	clock := fixedNow
	lim := ratelimit.New(1, 2, ratelimit.WithClock(func() time.Time { return clock }))
	st := store.NewMemory(0)
	defer st.Close()
	srv := New(Options{Store: st, BaseURL: "https://sho.rt", Limiter: lim})

	get := func(remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/links/none", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	for i := range 2 {
		if rec := get("192.0.2.1:1111"); rec.Code != http.StatusNotFound {
			t.Fatalf("request %d: status %d, want 404 (allowed)", i, rec.Code)
		}
	}
	rec := get("192.0.2.1:2222") // same IP, different port
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra != "1" {
		t.Fatalf("Retry-After = %q, want 1", ra)
	}
	if rec := get("192.0.2.2:1111"); rec.Code != http.StatusNotFound {
		t.Fatalf("other client: status %d, want 404", rec.Code)
	}

	// Health checks bypass the limiter.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "192.0.2.1:1111"
	hrec := httptest.NewRecorder()
	srv.ServeHTTP(hrec, req)
	if hrec.Code != http.StatusOK {
		t.Fatalf("healthz while limited: %d", hrec.Code)
	}

	clock = clock.Add(time.Second)
	if rec := get("192.0.2.1:1111"); rec.Code != http.StatusNotFound {
		t.Fatalf("after refill: status %d", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		trustProxy bool
		remote     string
		xff        []string
		want       string
	}{
		{name: "peer address", remote: "198.51.100.4:5000", want: "198.51.100.4"},
		{name: "ipv6 peer", remote: "[2001:db8::1]:5000", want: "2001:db8::1"},
		{name: "xff ignored when untrusted", remote: "198.51.100.4:5000", xff: []string{"203.0.113.9"}, want: "198.51.100.4"},
		{name: "xff single", trustProxy: true, remote: "10.0.0.1:80", xff: []string{"203.0.113.9"}, want: "203.0.113.9"},
		{name: "xff uses right-most", trustProxy: true, remote: "10.0.0.1:80", xff: []string{"1.1.1.1, 203.0.113.9"}, want: "203.0.113.9"},
		{name: "xff multiple headers", trustProxy: true, remote: "10.0.0.1:80", xff: []string{"1.1.1.1", "203.0.113.9"}, want: "203.0.113.9"},
		{name: "xff garbage falls back", trustProxy: true, remote: "10.0.0.1:80", xff: []string{"not-an-ip"}, want: "10.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(tt.trustProxy)(req); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRandomCode(t *testing.T) {
	seen := make(map[string]bool)
	for range 1000 {
		c := randomCode(generatedLen)
		if len(c) != generatedLen || strings.Trim(c, codeAlphabet) != "" {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 990 {
		t.Fatalf("only %d unique codes out of 1000", len(seen))
	}
}
