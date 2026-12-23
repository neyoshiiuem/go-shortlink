// Package httpapi exposes the shortener over HTTP.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/neyoshiiuem/go-shortlink/internal/ratelimit"
	"github.com/neyoshiiuem/go-shortlink/internal/store"
)

const (
	maxBodyBytes   = 8 << 10
	maxURLLength   = 2048
	maxTTL         = 365 * 24 * time.Hour
	generatedLen   = 7
	maxGenAttempts = 5
	codeAlphabet   = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var (
	customCodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)
	// Codes that would be confusing next to real routes.
	reservedCodes = map[string]bool{"api": true, "healthz": true, "favicon.ico": true, "robots.txt": true}
)

// Options configures a Server.
type Options struct {
	Store      store.Store
	BaseURL    string             // e.g. "https://sho.rt", no trailing slash
	Limiter    *ratelimit.Limiter // nil disables rate limiting
	Logger     *slog.Logger       // nil discards logs
	TrustProxy bool               // use X-Forwarded-For for the client IP
	Now        func() time.Time   // nil means time.Now
}

// Server holds the dependencies used by the HTTP handlers.
type Server struct {
	store   store.Store
	baseURL string
	log     *slog.Logger
	now     func() time.Time
	handler http.Handler
}

// New builds a Server and its routing table.
func New(opts Options) *Server {
	s := &Server{
		store:   opts.Store,
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		log:     opts.Logger,
		now:     opts.Now,
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}

	ip := clientIP(opts.TrustProxy)
	limit := func(h http.Handler) http.Handler { return h }
	if opts.Limiter != nil {
		limit = func(h http.Handler) http.Handler { return rateLimit(opts.Limiter, ip, h) }
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth) // not rate limited: used by probes
	mux.Handle("POST /api/links", limit(http.HandlerFunc(s.handleCreate)))
	mux.Handle("GET /api/links/{code}", limit(http.HandlerFunc(s.handleStats)))
	mux.Handle("GET /{code}", limit(http.HandlerFunc(s.handleRedirect)))

	s.handler = logRequests(s.log, ip, recoverer(s.log, mux))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type createRequest struct {
	URL        string `json:"url"`
	CustomCode string `json:"custom_code,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

type linkResponse struct {
	Code      string     `json:"code"`
	ShortURL  string     `json:"short_url"`
	URL       string     `json:"url"`
	Hits      int64      `json:"hits"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (s *Server) toResponse(l store.Link) linkResponse {
	resp := linkResponse{
		Code:      l.Code,
		ShortURL:  s.baseURL + "/" + l.Code,
		URL:       l.URL,
		Hits:      l.Hits,
		CreatedAt: l.CreatedAt.UTC(),
	}
	if !l.ExpiresAt.IsZero() {
		exp := l.ExpiresAt.UTC()
		resp.ExpiresAt = &exp
	}
	return resp
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	target, err := validateTarget(req.URL)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// Compare in seconds so huge values cannot overflow time.Duration.
	if req.TTLSeconds < 0 || req.TTLSeconds > int64(maxTTL/time.Second) {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("ttl_seconds must be between 1 and %d", int64(maxTTL/time.Second)))
		return
	}

	now := s.now().UTC().Truncate(time.Millisecond)
	link := store.Link{URL: target, CreatedAt: now}
	if req.TTLSeconds > 0 {
		link.ExpiresAt = now.Add(time.Duration(req.TTLSeconds) * time.Second)
	}

	if req.CustomCode != "" {
		if !customCodeRe.MatchString(req.CustomCode) || reservedCodes[strings.ToLower(req.CustomCode)] {
			writeError(w, http.StatusUnprocessableEntity, "custom_code must be 3-32 characters of letters, digits, '-' or '_' and not a reserved word")
			return
		}
		link.Code = req.CustomCode
		err = s.store.Create(r.Context(), link)
	} else {
		err = s.createWithGeneratedCode(r.Context(), &link)
	}

	switch {
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, "code already in use")
		return
	case err != nil:
		s.log.ErrorContext(r.Context(), "create link", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	resp := s.toResponse(link)
	w.Header().Set("Location", "/api/links/"+link.Code)
	writeJSON(w, http.StatusCreated, resp)
}

// createWithGeneratedCode retries on the (rare) collision of a random code.
func (s *Server) createWithGeneratedCode(ctx context.Context, link *store.Link) error {
	for range maxGenAttempts {
		link.Code = randomCode(generatedLen)
		err := s.store.Create(ctx, *link)
		if !errors.Is(err, store.ErrExists) {
			return err
		}
	}
	return fmt.Errorf("could not generate a free code after %d attempts", maxGenAttempts)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	l, err := s.store.Get(r.Context(), r.PathValue("code"))
	if s.storeError(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, s.toResponse(l))
}

func (s *Server) handleRedirect(w http.ResponseWriter, r *http.Request) {
	l, err := s.store.Resolve(r.Context(), r.PathValue("code"))
	if s.storeError(w, r, err) {
		return
	}
	// Every visit should reach us so the hit counter stays accurate.
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, l.URL, http.StatusFound)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.log.WarnContext(r.Context(), "health check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// storeError writes an error response for err and reports whether it did.
func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "link not found")
	default:
		s.log.ErrorContext(r.Context(), "store", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
	return true
}

func validateTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("url is required")
	}
	if len(raw) > maxURLLength {
		return "", fmt.Errorf("url must be at most %d characters", maxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("url is not valid")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("url must use http or https")
	}
	if u.Hostname() == "" {
		return "", errors.New("url must include a host")
	}
	if u.User != nil {
		return "", errors.New("url must not contain credentials")
	}
	return u.String(), nil
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.As(err, &maxErr):
			return fmt.Errorf("request body must be at most %d bytes", maxBodyBytes)
		case errors.Is(err, io.EOF):
			return errors.New("request body is empty")
		default:
			return fmt.Errorf("invalid JSON: %v", err)
		}
	}
	if dec.More() {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func randomCode(n int) string {
	// rand.Text would be simpler but its alphabet includes characters that
	// are easy to misread; this one drops 0/O, 1/l/I.
	buf := make([]byte, n)
	_, _ = rand.Read(buf) // crypto/rand.Read never returns an error
	for i, b := range buf {
		// 256 % 57 != 0, so this has a slight bias. That is acceptable for
		// short codes, which are not secrets.
		buf[i] = codeAlphabet[int(b)%len(codeAlphabet)]
	}
	return string(buf)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
