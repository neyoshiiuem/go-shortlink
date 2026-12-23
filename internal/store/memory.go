package store

import (
	"context"
	"sync"
	"time"
)

// Memory is a concurrency-safe in-memory Store. Expired links are removed
// lazily on access and periodically by a background sweeper.
type Memory struct {
	mu    sync.RWMutex
	links map[string]Link
	now   func() time.Time

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// MemoryOption configures a Memory store.
type MemoryOption func(*Memory)

// WithClock overrides the time source; intended for tests.
func WithClock(now func() time.Time) MemoryOption {
	return func(m *Memory) { m.now = now }
}

// NewMemory returns an empty in-memory store. If sweepInterval > 0 a
// goroutine removes expired links at that interval until Close is called.
func NewMemory(sweepInterval time.Duration, opts ...MemoryOption) *Memory {
	m := &Memory{
		links: make(map[string]Link),
		now:   time.Now,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	for _, o := range opts {
		o(m)
	}
	if sweepInterval > 0 {
		go m.sweepLoop(sweepInterval)
	} else {
		close(m.done)
	}
	return m
}

func (m *Memory) Create(_ context.Context, l Link) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.links[l.Code]; ok && !existing.Expired(m.now()) {
		return ErrExists
	}
	m.links[l.Code] = l
	return nil
}

func (m *Memory) Get(_ context.Context, code string) (Link, error) {
	m.mu.RLock()
	l, ok := m.links[code]
	m.mu.RUnlock()
	if !ok || l.Expired(m.now()) {
		return Link{}, ErrNotFound
	}
	return l, nil
}

func (m *Memory) Resolve(_ context.Context, code string) (Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.links[code]
	if !ok {
		return Link{}, ErrNotFound
	}
	if l.Expired(m.now()) {
		delete(m.links, code)
		return Link{}, ErrNotFound
	}
	l.Hits++
	m.links[code] = l
	return l, nil
}

func (m *Memory) Ping(context.Context) error { return nil }

// Close stops the sweeper. It is safe to call more than once.
func (m *Memory) Close() error {
	m.stopOnce.Do(func() { close(m.stop) })
	<-m.done
	return nil
}

// Sweep removes all expired links and returns how many were removed.
func (m *Memory) Sweep() int {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for code, l := range m.links {
		if l.Expired(now) {
			delete(m.links, code)
			n++
		}
	}
	return n
}

// Len returns the number of stored links, including expired ones that
// have not been swept yet.
func (m *Memory) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.links)
}

func (m *Memory) sweepLoop(interval time.Duration) {
	defer close(m.done)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.Sweep()
		case <-m.stop:
			return
		}
	}
}
