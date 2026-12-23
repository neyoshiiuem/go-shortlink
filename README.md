# go-shortlink

A URL shortener HTTP service written in Go. It has a hand-written
per-client token-bucket rate limiter and pluggable storage (in-memory or
Redis). It uses the standard library `net/http` router; the only third-party
dependency is the Redis client.

## Features

- Create short links with a generated or custom code and an optional TTL
- `302` redirects with an atomic hit counter
- Link statistics endpoint
- Storage behind an interface: concurrency-safe in-memory store (default) or Redis
- Per-client-IP token-bucket rate limiting with `Retry-After` on `429`
- Structured JSON logs (`log/slog`), graceful shutdown, configuration via environment variables

## Quick start

```sh
make run                      # in-memory store on :8080
```

With Redis via Docker Compose:

```sh
docker compose up --build
```

## API

### Create a link

`POST /api/links`

| Field         | Type   | Required | Notes                                                     |
|---------------|--------|----------|-----------------------------------------------------------|
| `url`         | string | yes      | Absolute `http`/`https` URL, max 2048 chars, no `user:pass@` |
| `custom_code` | string | no       | 3-32 chars of `A-Z a-z 0-9 - _`; a few route names are reserved |
| `ttl_seconds` | int    | no       | 1 to 31536000 (one year); omit for a link that never expires |

```sh
curl -s -X POST localhost:8080/api/links \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://go.dev/doc/","custom_code":"godocs","ttl_seconds":3600}'
```

```json
{"code":"godocs","short_url":"http://localhost:8080/godocs","url":"https://go.dev/doc/","hits":0,"created_at":"2026-12-23T05:13:12.866Z","expires_at":"2026-12-23T06:13:12.866Z"}
```

Responses: `201` created, `400` malformed JSON, `409` custom code already in
use, `422` validation failure, `429` rate limited. Errors have the form
`{"error":"..."}`.

### Follow a link

`GET /{code}` returns `302 Found` with a `Location` header and increments
the hit counter. Unknown or expired codes return `404`. The response sets
`Cache-Control: private, no-store` so browsers do not skip the server and
undercount hits.

```sh
curl -i localhost:8080/godocs
```

### Link statistics

`GET /api/links/{code}` returns the same object as the create endpoint, with
the current `hits`. Reading statistics does not count as a hit.

```sh
curl -s localhost:8080/api/links/godocs
```

### Health check

`GET /healthz` returns `200 {"status":"ok"}`, or `503` if the store is
unreachable. It is not rate limited, so orchestrator probes are never
throttled.

## Configuration

| Variable           | Default                 | Description                                            |
|--------------------|-------------------------|--------------------------------------------------------|
| `ADDR`             | `:8080`                 | Listen address                                         |
| `BASE_URL`         | `http://localhost:8080` | Public base URL used to build `short_url`              |
| `STORE`            | `memory`                | `memory` or `redis`                                    |
| `REDIS_URL`        |                         | Required when `STORE=redis`, e.g. `redis://host:6379/0` |
| `RATE_LIMIT_RPS`   | `5`                     | Tokens refilled per second, per client IP              |
| `RATE_LIMIT_BURST` | `10`                    | Bucket capacity (maximum burst)                        |
| `TRUST_PROXY`      | `false`                 | Use the right-most `X-Forwarded-For` entry as client IP |
| `SHUTDOWN_TIMEOUT` | `10s`                   | Time allowed for in-flight requests on shutdown        |
| `LOG_LEVEL`        | `info`                  | `debug`, `info`, `warn` or `error`                     |

Invalid values make the service exit at startup with a clear error instead
of falling back silently.

## Design decisions

### Token bucket for rate limiting

A token bucket allows short bursts (a page that fires several requests at
once) while enforcing a steady long-term rate, and it reports exactly how
long a client must wait, which maps directly to `Retry-After`. A fixed
window counter is simpler but lets a client send twice the limit across a
window boundary. A sliding log is precise but stores a timestamp per request.

Implementation notes (`internal/ratelimit`):

- **Lazy refill.** A bucket stores only its token count and last update time.
  Tokens are added from the elapsed time when the key is next seen, so there
  is no per-client goroutine or ticker.
- **Sharded locking.** Keys are hashed across 32 shards, each with its own
  mutex, so requests from different clients rarely contend.
- **Bounded memory.** A background task evicts buckets that have been idle
  long enough to refill completely. Such a bucket is indistinguishable from
  a new one, so eviction does not change behaviour.
- **Client identity.** By default the TCP peer address is used, which cannot
  be spoofed. `TRUST_PROXY=true` uses the right-most `X-Forwarded-For` value
  (the address seen by the proxy directly in front of the service); the
  left-most values are client-controlled.

The limiter is per process. With several replicas each enforces its own
limit; a shared limit would need Redis-backed buckets, which is left out
to keep the hot path free of network calls.

### Storage interface

Handlers depend on a small `store.Store` interface (`Create`, `Get`,
`Resolve`, `Ping`, `Close`), not on a database. This keeps HTTP tests fast
and deterministic, and makes the backend a deployment choice.

Both implementations pass the same conformance suite
(`internal/store/storetest`), which covers duplicates, hit counting under
concurrency, concurrent creation of the same code, and expiry.

- **Memory**: a map behind a `sync.RWMutex`. Expired links are treated as
  missing on read and removed by a periodic sweeper. Data is lost on restart.
- **Redis**: one hash per link. Creation and hit increments run as Lua
  scripts so "check, then write" is atomic, and expiry uses native key TTLs.
  `Resolve` checks that the key exists before `HINCRBY`, which would
  otherwise recreate an expired link as a hash without a TTL.

`Resolve` increments and returns the link in one call so the redirect path
costs a single store round trip.

### Other choices

- Generated codes are 7 characters from a 57-character alphabet without
  look-alikes (`0/O`, `1/l/I`), using `crypto/rand`. Collisions are retried.
- Request bodies are capped at 8 KiB and unknown JSON fields are rejected.
- Internal errors are logged with detail but returned to clients as a
  generic message.

## Project layout

```
cmd/shortlink/          entry point: config, wiring, graceful shutdown
internal/config/        environment parsing and validation
internal/httpapi/       handlers, rate-limit / logging / recovery middleware
internal/ratelimit/     token-bucket limiter and benchmarks
internal/store/         Store interface, memory and Redis implementations
internal/store/storetest/  conformance suite shared by both stores
```

## Development

Requires Go 1.26.

```sh
make test        # go test -race ./...
make vet         # go vet ./...
make bench       # rate limiter benchmarks
make cover       # coverage summary
make build       # binary in bin/shortlink
```

Redis tests are skipped unless `REDIS_URL` is set:

```sh
docker compose up -d redis
REDIS_URL=redis://localhost:6379/15 go test -race -run Redis -v ./internal/store/
```

Each Redis test uses a unique key prefix and deletes its keys afterwards.
CI runs the full suite, including Redis, against a Redis service container.

## License

[MIT](LICENSE)
