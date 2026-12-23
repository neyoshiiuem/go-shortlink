package store

import (
	"context"
	"testing"
)

// CleanupKeys deletes every key under prefix. It is defined in a _test.go
// file of package store so external tests can use it while the Redis
// client itself stays unexported.
func CleanupKeys(t *testing.T, r *Redis, prefix string) {
	ctx := context.Background()
	iter := r.client.Scan(ctx, 0, prefix+"*", 100).Iterator()
	for iter.Next(ctx) {
		r.client.Del(ctx, iter.Val())
	}
	if err := iter.Err(); err != nil {
		t.Logf("cleanup scan: %v", err)
	}
}
