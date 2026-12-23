package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis stores each link as a hash at "<prefix><code>". Expiry is delegated
// to Redis key TTLs, so expired links disappear without a sweeper.
type Redis struct {
	client *redis.Client
	prefix string
}

// createScript inserts the hash only if the key does not exist and applies
// the TTL in the same atomic step.
var createScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 1 then
  return 0
end
redis.call("HSET", KEYS[1], "url", ARGV[1], "created_at", ARGV[2], "expires_at", ARGV[3], "hits", 0)
local ttl = tonumber(ARGV[4])
if ttl > 0 then
  redis.call("PEXPIRE", KEYS[1], ttl)
end
return 1
`)

// resolveScript increments hits only for an existing key (HINCRBY would
// otherwise create a new, TTL-less hash) and returns the full hash.
var resolveScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then
  return false
end
redis.call("HINCRBY", KEYS[1], "hits", 1)
return redis.call("HGETALL", KEYS[1])
`)

// NewRedis connects using a redis:// URL and verifies the connection.
func NewRedis(ctx context.Context, url, keyPrefix string) (*Redis, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &Redis{client: client, prefix: keyPrefix}, nil
}

func (r *Redis) key(code string) string { return r.prefix + code }

func (r *Redis) Create(ctx context.Context, l Link) error {
	var ttlMs int64
	var expires string
	if !l.ExpiresAt.IsZero() {
		ttlMs = time.Until(l.ExpiresAt).Milliseconds()
		if ttlMs <= 0 {
			return fmt.Errorf("store: link %q is already expired", l.Code)
		}
		expires = strconv.FormatInt(l.ExpiresAt.UnixMilli(), 10)
	}
	created := strconv.FormatInt(l.CreatedAt.UnixMilli(), 10)

	ok, err := createScript.Run(ctx, r.client, []string{r.key(l.Code)}, l.URL, created, expires, ttlMs).Int()
	if err != nil {
		return fmt.Errorf("redis create: %w", err)
	}
	if ok == 0 {
		return ErrExists
	}
	return nil
}

func (r *Redis) Get(ctx context.Context, code string) (Link, error) {
	fields, err := r.client.HGetAll(ctx, r.key(code)).Result()
	if err != nil {
		return Link{}, fmt.Errorf("redis get: %w", err)
	}
	if len(fields) == 0 {
		return Link{}, ErrNotFound
	}
	return linkFromHash(code, fields)
}

func (r *Redis) Resolve(ctx context.Context, code string) (Link, error) {
	res, err := resolveScript.Run(ctx, r.client, []string{r.key(code)}).StringSlice()
	if errors.Is(err, redis.Nil) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, fmt.Errorf("redis resolve: %w", err)
	}
	fields := make(map[string]string, len(res)/2)
	for i := 0; i+1 < len(res); i += 2 {
		fields[res[i]] = res[i+1]
	}
	return linkFromHash(code, fields)
}

func (r *Redis) Ping(ctx context.Context) error { return r.client.Ping(ctx).Err() }

func (r *Redis) Close() error { return r.client.Close() }

func linkFromHash(code string, f map[string]string) (Link, error) {
	l := Link{Code: code, URL: f["url"]}
	created, err := strconv.ParseInt(f["created_at"], 10, 64)
	if err != nil {
		return Link{}, fmt.Errorf("store: corrupt created_at for %q: %w", code, err)
	}
	l.CreatedAt = time.UnixMilli(created).UTC()
	if v := f["expires_at"]; v != "" {
		exp, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return Link{}, fmt.Errorf("store: corrupt expires_at for %q: %w", code, err)
		}
		l.ExpiresAt = time.UnixMilli(exp).UTC()
	}
	if l.Hits, err = strconv.ParseInt(f["hits"], 10, 64); err != nil {
		return Link{}, fmt.Errorf("store: corrupt hits for %q: %w", code, err)
	}
	return l, nil
}
