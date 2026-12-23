package config

import (
	"log/slog"
	"testing"
	"time"
)

func lookupFrom(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := FromLookup(lookupFrom(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Config{
		Addr:            ":8080",
		BaseURL:         "http://localhost:8080",
		Store:           "memory",
		RateLimitRPS:    5,
		RateLimitBurst:  10,
		ShutdownTimeout: 10 * time.Second,
		LogLevel:        slog.LevelInfo,
	}
	if cfg != want {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

func TestFromLookup(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr bool
		check   func(t *testing.T, c Config)
	}{
		{
			name: "overrides",
			env: map[string]string{
				"ADDR": ":9000", "BASE_URL": "https://sho.rt/", "RATE_LIMIT_RPS": "2.5",
				"RATE_LIMIT_BURST": "3", "TRUST_PROXY": "true", "LOG_LEVEL": "debug",
			},
			check: func(t *testing.T, c Config) {
				if c.Addr != ":9000" || c.BaseURL != "https://sho.rt" || c.RateLimitRPS != 2.5 ||
					c.RateLimitBurst != 3 || !c.TrustProxy || c.LogLevel != slog.LevelDebug {
					t.Errorf("unexpected config: %+v", c)
				}
			},
		},
		{name: "redis without url", env: map[string]string{"STORE": "redis"}, wantErr: true},
		{name: "redis with url", env: map[string]string{"STORE": "redis", "REDIS_URL": "redis://localhost:6379/0"}},
		{name: "unknown store", env: map[string]string{"STORE": "postgres"}, wantErr: true},
		{name: "bad rps", env: map[string]string{"RATE_LIMIT_RPS": "0"}, wantErr: true},
		{name: "bad burst", env: map[string]string{"RATE_LIMIT_BURST": "x"}, wantErr: true},
		{name: "bad base url", env: map[string]string{"BASE_URL": "localhost:8080"}, wantErr: true},
		{name: "bad log level", env: map[string]string{"LOG_LEVEL": "loud"}, wantErr: true},
		{name: "bad timeout", env: map[string]string{"SHUTDOWN_TIMEOUT": "soon"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := FromLookup(lookupFrom(tt.env))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.check != nil && err == nil {
				tt.check(t, cfg)
			}
		})
	}
}
