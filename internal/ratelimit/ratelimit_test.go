package ratelimit

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func TestAllowSequence(t *testing.T) {
	type step struct {
		advance   time.Duration
		wantOK    bool
		wantRetry time.Duration
	}
	tests := []struct {
		name  string
		rate  float64
		burst int
		steps []step
	}{
		{
			name: "burst then reject", rate: 1, burst: 3,
			steps: []step{
				{wantOK: true}, {wantOK: true}, {wantOK: true},
				{wantOK: false, wantRetry: time.Second},
			},
		},
		{
			name: "refills over time", rate: 2, burst: 1,
			steps: []step{
				{wantOK: true},
				{wantOK: false, wantRetry: 500 * time.Millisecond},
				{advance: 250 * time.Millisecond, wantOK: false, wantRetry: 250 * time.Millisecond},
				{advance: 250 * time.Millisecond, wantOK: true},
			},
		},
		{
			name: "refill is capped at burst", rate: 10, burst: 2,
			steps: []step{
				{wantOK: true}, {wantOK: true},
				{advance: time.Hour, wantOK: true},
				{wantOK: true},
				{wantOK: false, wantRetry: 100 * time.Millisecond},
			},
		},
		{
			name: "fractional rate", rate: 0.5, burst: 1,
			steps: []step{
				{wantOK: true},
				{wantOK: false, wantRetry: 2 * time.Second},
				{advance: 1500 * time.Millisecond, wantOK: false, wantRetry: 500 * time.Millisecond},
				{advance: 500 * time.Millisecond, wantOK: true},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clk := newClock()
			l := New(tt.rate, tt.burst, WithClock(clk.Now))
			for i, s := range tt.steps {
				clk.Advance(s.advance)
				ok, retry := l.Allow("client")
				if ok != s.wantOK || retry != s.wantRetry {
					t.Fatalf("step %d: got (%v, %v), want (%v, %v)", i, ok, retry, s.wantOK, s.wantRetry)
				}
			}
		})
	}
}

func TestKeysAreIndependent(t *testing.T) {
	clk := newClock()
	l := New(1, 1, WithClock(clk.Now))
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("a: first request rejected")
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("a: second request allowed")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("b should have its own bucket")
	}
}

func TestClockGoingBackwards(t *testing.T) {
	clk := newClock()
	l := New(1, 1, WithClock(clk.Now))
	l.Allow("k")
	clk.Advance(-time.Hour)
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("a backwards clock must not grant tokens")
	}
}

func TestCleanup(t *testing.T) {
	clk := newClock()
	l := New(1, 5, WithClock(clk.Now))
	l.Allow("old")
	clk.Advance(10 * time.Second)
	l.Allow("fresh")

	if n := l.Cleanup(5 * time.Second); n != 1 {
		t.Fatalf("Cleanup removed %d, want 1", n)
	}
	if l.Len() != 1 {
		t.Fatalf("Len = %d, want 1", l.Len())
	}
	if l.FullRefill() != 5*time.Second {
		t.Fatalf("FullRefill = %v, want 5s", l.FullRefill())
	}
}

func TestConcurrentAllowNeverExceedsBurst(t *testing.T) {
	clk := newClock() // frozen: no refill during the test
	const burst = 50
	l := New(1, burst, WithClock(clk.Now))

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 100 {
				if ok, _ := l.Allow("shared"); ok {
					allowed.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got != burst {
		t.Fatalf("allowed %d requests, want exactly %d", got, burst)
	}
}

func TestNewPanicsOnInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		rate  float64
		burst int
	}{{0, 1}, {-1, 1}, {1, 0}} {
		t.Run(strconv.FormatFloat(tc.rate, 'f', -1, 64)+"/"+strconv.Itoa(tc.burst), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			New(tc.rate, tc.burst)
		})
	}
}

// BenchmarkAllowSingleKey measures the hot path for one client.
func BenchmarkAllowSingleKey(b *testing.B) {
	l := New(1e9, 1<<30)
	for b.Loop() {
		l.Allow("203.0.113.7")
	}
}

// BenchmarkAllowParallelManyKeys simulates many distinct clients hitting
// the limiter concurrently, which exercises shard distribution.
func BenchmarkAllowParallelManyKeys(b *testing.B) {
	l := New(1e9, 1<<30)
	keys := make([]string, 4096)
	for i := range keys {
		keys[i] = "10.0." + strconv.Itoa(i/256) + "." + strconv.Itoa(i%256)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			l.Allow(keys[i%len(keys)])
			i++
		}
	})
}

// BenchmarkAllowParallelSingleKey is the worst case: every goroutine
// contends on the same bucket and therefore the same shard lock.
func BenchmarkAllowParallelSingleKey(b *testing.B) {
	l := New(1e9, 1<<30)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			l.Allow("203.0.113.7")
		}
	})
}
