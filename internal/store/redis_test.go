package store_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/neyoshiiuem/go-shortlink/internal/store"
	"github.com/neyoshiiuem/go-shortlink/internal/store/storetest"
)

// TestRedisConformance runs against a real Redis. Set REDIS_URL, e.g.
// REDIS_URL=redis://localhost:6379/15, to enable it.
func TestRedisConformance(t *testing.T) {
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL not set; skipping Redis integration tests")
	}
	run := time.Now().UnixNano()
	n := 0
	storetest.Run(t, func(t *testing.T) store.Store {
		n++
		// A unique prefix per subtest keeps runs isolated without FLUSHDB.
		prefix := fmt.Sprintf("shortlink-test:%d:%d:", run, n)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, err := store.NewRedis(ctx, url, prefix)
		if err != nil {
			t.Fatalf("NewRedis: %v", err)
		}
		t.Cleanup(func() {
			store.CleanupKeys(t, r, prefix)
			_ = r.Close()
		})
		return r
	})
}
