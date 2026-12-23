package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/neyoshiiuem/go-shortlink/internal/store"
	"github.com/neyoshiiuem/go-shortlink/internal/store/storetest"
)

func TestMemoryConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		m := store.NewMemory(0)
		t.Cleanup(func() { _ = m.Close() })
		return m
	})
}

func TestMemorySweep(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	m := store.NewMemory(0, store.WithClock(clock))
	defer m.Close()

	ctx := context.Background()
	links := []store.Link{
		{Code: "forever", URL: "https://a.example"},
		{Code: "short", URL: "https://b.example", ExpiresAt: now.Add(time.Minute)},
		{Code: "long", URL: "https://c.example", ExpiresAt: now.Add(time.Hour)},
	}
	for _, l := range links {
		if err := m.Create(ctx, l); err != nil {
			t.Fatal(err)
		}
	}

	now = now.Add(30 * time.Minute)
	if got := m.Sweep(); got != 1 {
		t.Fatalf("Sweep removed %d, want 1", got)
	}
	if m.Len() != 2 {
		t.Fatalf("Len = %d, want 2", m.Len())
	}
	if _, err := m.Get(ctx, "short"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected short to be gone, err = %v", err)
	}
}

func TestMemoryBackgroundSweeper(t *testing.T) {
	m := store.NewMemory(10 * time.Millisecond)
	defer m.Close()
	now := time.Now()
	if err := m.Create(context.Background(), store.Link{Code: "x", URL: "https://x.example", ExpiresAt: now.Add(20 * time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for m.Len() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("sweeper did not remove expired link")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMemoryCloseIdempotent(t *testing.T) {
	m := store.NewMemory(time.Millisecond)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
