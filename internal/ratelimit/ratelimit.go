// Package ratelimit implements a keyed token-bucket rate limiter.
//
// Each key (typically a client IP) owns a bucket holding up to Burst
// tokens. Tokens refill continuously at Rate per second. A request consumes
// one token; if none is available the request is rejected and the caller is
// told how long until the next token arrives.
//
// Buckets are refilled lazily: no goroutine ticks per bucket. The refill is
// computed from the elapsed time whenever a key is touched, so the cost of
// an idle client is one small map entry, and those are evicted by Cleanup.
package ratelimit

import (
	"hash/maphash"
	"math"
	"sync"
	"time"
)

const shardCount = 32

// Limiter is a set of token buckets keyed by string. It is safe for
// concurrent use. The zero value is not usable; call New.
type Limiter struct {
	rate   float64 // tokens per second
	burst  float64 // bucket capacity
	now    func() time.Time
	seed   maphash.Seed
	shards [shardCount]shard
}

// The key space is split across shards, each with its own mutex, so that
// requests from different clients rarely contend on the same lock.
type shard struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// Option configures a Limiter.
type Option func(*Limiter)

// WithClock overrides the time source; intended for tests.
func WithClock(now func() time.Time) Option {
	return func(l *Limiter) { l.now = now }
}

// New returns a limiter allowing rate requests per second per key with
// bursts of up to burst requests. It panics if rate <= 0 or burst < 1,
// since those values cannot describe a working limiter.
func New(rate float64, burst int, opts ...Option) *Limiter {
	if rate <= 0 || burst < 1 {
		panic("ratelimit: rate must be > 0 and burst >= 1")
	}
	l := &Limiter{
		rate:  rate,
		burst: float64(burst),
		now:   time.Now,
		seed:  maphash.MakeSeed(),
	}
	for i := range l.shards {
		l.shards[i].buckets = make(map[string]*bucket)
	}
	for _, o := range opts {
		o(l)
	}
	return l
}

// Allow consumes one token for key. If no token is available it returns
// false and the duration after which a retry would succeed.
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	now := l.now()
	s := l.shardFor(key)

	s.mu.Lock()
	defer s.mu.Unlock()

	b, exists := s.buckets[key]
	if !exists {
		// New clients start with a full bucket.
		s.buckets[key] = &bucket{tokens: l.burst - 1, last: now}
		return true, 0
	}

	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	missing := 1 - b.tokens
	wait := time.Duration(math.Ceil(missing / l.rate * float64(time.Second)))
	return false, wait
}

// Cleanup removes buckets that have been idle for at least idle and
// returns the number removed. A bucket idle long enough to have refilled
// completely is indistinguishable from a new one, so idle should be at
// least Burst/Rate seconds for eviction to be invisible to clients.
func (l *Limiter) Cleanup(idle time.Duration) int {
	now := l.now()
	removed := 0
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		for k, b := range s.buckets {
			if now.Sub(b.last) >= idle {
				delete(s.buckets, k)
				removed++
			}
		}
		s.mu.Unlock()
	}
	return removed
}

// Len returns the number of tracked keys.
func (l *Limiter) Len() int {
	n := 0
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		n += len(s.buckets)
		s.mu.Unlock()
	}
	return n
}

// FullRefill is the time an empty bucket needs to refill completely.
func (l *Limiter) FullRefill() time.Duration {
	return time.Duration(l.burst / l.rate * float64(time.Second))
}

func (l *Limiter) refill(b *bucket, now time.Time) {
	elapsed := now.Sub(b.last).Seconds()
	if elapsed <= 0 {
		return // clock did not advance (or went backwards); add nothing
	}
	b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
	b.last = now
}

func (l *Limiter) shardFor(key string) *shard {
	return &l.shards[maphash.String(l.seed, key)%shardCount]
}
