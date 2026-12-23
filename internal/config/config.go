// Package config loads service configuration from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings for the service.
type Config struct {
	Addr            string        // listen address, e.g. ":8080"
	BaseURL         string        // public base used to build short URLs
	Store           string        // "memory" or "redis"
	RedisURL        string        // required when Store == "redis"
	RateLimitRPS    float64       // tokens added per second per client
	RateLimitBurst  int           // bucket capacity per client
	TrustProxy      bool          // honour X-Forwarded-For for client IP
	ShutdownTimeout time.Duration // grace period for in-flight requests
	LogLevel        slog.Level
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return FromLookup(os.LookupEnv)
}

// FromLookup builds a Config using the given lookup function. It exists so
// tests can supply an environment without mutating the real one.
func FromLookup(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}

	cfg := Config{
		Addr:     get("ADDR", ":8080"),
		BaseURL:  strings.TrimRight(get("BASE_URL", "http://localhost:8080"), "/"),
		Store:    strings.ToLower(get("STORE", "memory")),
		RedisURL: get("REDIS_URL", ""),
	}

	var err error
	if cfg.RateLimitRPS, err = strconv.ParseFloat(get("RATE_LIMIT_RPS", "5"), 64); err != nil || cfg.RateLimitRPS <= 0 {
		return Config{}, fmt.Errorf("RATE_LIMIT_RPS must be a positive number")
	}
	if cfg.RateLimitBurst, err = strconv.Atoi(get("RATE_LIMIT_BURST", "10")); err != nil || cfg.RateLimitBurst < 1 {
		return Config{}, fmt.Errorf("RATE_LIMIT_BURST must be an integer >= 1")
	}
	if cfg.TrustProxy, err = strconv.ParseBool(get("TRUST_PROXY", "false")); err != nil {
		return Config{}, fmt.Errorf("TRUST_PROXY must be a boolean: %w", err)
	}
	if cfg.ShutdownTimeout, err = time.ParseDuration(get("SHUTDOWN_TIMEOUT", "10s")); err != nil || cfg.ShutdownTimeout <= 0 {
		return Config{}, fmt.Errorf("SHUTDOWN_TIMEOUT must be a positive duration")
	}
	if err = cfg.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: %w", err)
	}

	if u, perr := url.Parse(cfg.BaseURL); perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Config{}, fmt.Errorf("BASE_URL must be an absolute http(s) URL, got %q", cfg.BaseURL)
	}

	switch cfg.Store {
	case "memory":
	case "redis":
		if cfg.RedisURL == "" {
			return Config{}, fmt.Errorf("REDIS_URL is required when STORE=redis")
		}
	default:
		return Config{}, fmt.Errorf("STORE must be \"memory\" or \"redis\", got %q", cfg.Store)
	}

	return cfg, nil
}
