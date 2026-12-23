// Package storetest provides a conformance suite that every store.Store
// implementation must pass.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/neyoshiiuem/go-shortlink/internal/store"
)

// Run executes the conformance suite. newStore must return a fresh, empty
// store for each call.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	ctx := context.Background()

	t.Run("CreateAndGet", func(t *testing.T) {
		s := newStore(t)
		created := time.Now().UTC().Truncate(time.Millisecond)
		in := store.Link{Code: "abc", URL: "https://example.com", CreatedAt: created}
		if err := s.Create(ctx, in); err != nil {
			t.Fatalf("Create: %v", err)
		}
		got, err := s.Get(ctx, "abc")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.URL != in.URL || !got.CreatedAt.Equal(created) || got.Hits != 0 || !got.ExpiresAt.IsZero() {
			t.Fatalf("got %+v, want %+v", got, in)
		}
	})

	t.Run("DuplicateCode", func(t *testing.T) {
		s := newStore(t)
		l := store.Link{Code: "dup", URL: "https://a.example", CreatedAt: time.Now()}
		if err := s.Create(ctx, l); err != nil {
			t.Fatalf("first Create: %v", err)
		}
		l.URL = "https://b.example"
		if err := s.Create(ctx, l); !errors.Is(err, store.ErrExists) {
			t.Fatalf("second Create err = %v, want ErrExists", err)
		}
		got, _ := s.Get(ctx, "dup")
		if got.URL != "https://a.example" {
			t.Fatalf("original link was overwritten: %+v", got)
		}
	})

	t.Run("NotFound", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get err = %v, want ErrNotFound", err)
		}
		if _, err := s.Resolve(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Resolve err = %v, want ErrNotFound", err)
		}
		// Resolve on a missing code must not create it as a side effect.
		if _, err := s.Get(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get after Resolve err = %v, want ErrNotFound", err)
		}
	})

	t.Run("ResolveIncrementsHits", func(t *testing.T) {
		s := newStore(t)
		if err := s.Create(ctx, store.Link{Code: "hit", URL: "https://example.com", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		for i := int64(1); i <= 3; i++ {
			l, err := s.Resolve(ctx, "hit")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if l.Hits != i {
				t.Fatalf("hits = %d, want %d", l.Hits, i)
			}
		}
		if l, _ := s.Get(ctx, "hit"); l.Hits != 3 {
			t.Fatalf("Get hits = %d, want 3", l.Hits)
		}
	})

	t.Run("ConcurrentResolve", func(t *testing.T) {
		s := newStore(t)
		if err := s.Create(ctx, store.Link{Code: "conc", URL: "https://example.com", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		const workers, perWorker = 8, 25
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for range perWorker {
					if _, err := s.Resolve(ctx, "conc"); err != nil {
						t.Errorf("Resolve: %v", err)
						return
					}
				}
			})
		}
		wg.Wait()
		if l, _ := s.Get(ctx, "conc"); l.Hits != workers*perWorker {
			t.Fatalf("hits = %d, want %d", l.Hits, workers*perWorker)
		}
	})

	t.Run("ConcurrentCreateSameCode", func(t *testing.T) {
		s := newStore(t)
		const n = 16
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := range n {
			wg.Go(func() {
				errs <- s.Create(ctx, store.Link{Code: "race", URL: fmt.Sprintf("https://%d.example", i), CreatedAt: time.Now()})
			})
		}
		wg.Wait()
		close(errs)
		ok := 0
		for err := range errs {
			switch {
			case err == nil:
				ok++
			case !errors.Is(err, store.ErrExists):
				t.Fatalf("unexpected error: %v", err)
			}
		}
		if ok != 1 {
			t.Fatalf("%d creates succeeded, want exactly 1", ok)
		}
	})

	t.Run("Expiry", func(t *testing.T) {
		s := newStore(t)
		now := time.Now()
		l := store.Link{Code: "ttl", URL: "https://example.com", CreatedAt: now, ExpiresAt: now.Add(150 * time.Millisecond)}
		if err := s.Create(ctx, l); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, "ttl"); err != nil {
			t.Fatalf("Get before expiry: %v", err)
		}
		time.Sleep(300 * time.Millisecond)
		if _, err := s.Get(ctx, "ttl"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get after expiry err = %v, want ErrNotFound", err)
		}
		if _, err := s.Resolve(ctx, "ttl"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Resolve after expiry err = %v, want ErrNotFound", err)
		}
		// An expired code can be reused.
		if err := s.Create(ctx, store.Link{Code: "ttl", URL: "https://new.example", CreatedAt: time.Now()}); err != nil {
			t.Fatalf("re-Create after expiry: %v", err)
		}
	})

	t.Run("Ping", func(t *testing.T) {
		if err := newStore(t).Ping(ctx); err != nil {
			t.Fatalf("Ping: %v", err)
		}
	})
}
