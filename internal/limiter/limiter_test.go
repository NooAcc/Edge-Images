package limiter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edge-image/internal/config"
)

func TestNewCapacity(t *testing.T) {
	cases := map[int]int{
		0:  config.DefaultBatchConcurrency,
		-1: config.DefaultBatchConcurrency,
		3:  3,
	}
	for in, want := range cases {
		if got := New(in).Cap(); got != want {
			t.Fatalf("New(%d).Cap() = %d, want %d", in, got, want)
		}
	}
}

func TestAcquireBlocksWhenFull(t *testing.T) {
	l := New(1)
	if !l.Acquire(context.Background()) {
		t.Fatal("first acquire should succeed")
	}

	// Pool is full: a second acquire must give up once its context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if l.Acquire(ctx) {
		t.Fatal("acquire should fail while the pool is full")
	}

	l.Release()
	if !l.Acquire(context.Background()) {
		t.Fatal("acquire should succeed after release")
	}
	l.Release()
}

func TestNeverExceedsCapacity(t *testing.T) {
	const limit = 3
	l := New(limit)

	var cur, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !l.Acquire(context.Background()) {
				t.Error("acquire failed with a background context")
				return
			}
			defer l.Release()

			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			cur.Add(-1)
		}()
	}
	wg.Wait()

	if got := peak.Load(); got > limit {
		t.Fatalf("peak concurrency = %d, want <= %d", got, limit)
	}
}
