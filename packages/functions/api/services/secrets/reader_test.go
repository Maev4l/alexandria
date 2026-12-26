package secrets

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingReader returns a Reader that reads "key" without calling AWS, and counts its reads.
// The first `failures` reads fail.
func countingReader(failures int32) (*Reader, *atomic.Int32) {
	calls := &atomic.Int32{}
	r := NewReader("eu-central-1")
	r.fetch = func(context.Context, string) (string, error) {
		if calls.Add(1) <= failures {
			return "", errors.New("boom")
		}
		return "key", nil
	}
	return r, calls
}

func mustGet(t *testing.T, r *Reader) {
	t.Helper()
	got, err := r.Get(context.Background(), "p")
	if err != nil || got != "key" {
		t.Errorf("Get = %q, %v, want \"key\"", got, err)
	}
}

func TestReader_ReadsOnceAndCaches(t *testing.T) {
	r, calls := countingReader(0)
	mustGet(t, r)
	mustGet(t, r)
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch ran %d times, want 1", n)
	}
}

func TestReader_FailureIsNotCached(t *testing.T) {
	r, _ := countingReader(1)
	if _, err := r.Get(context.Background(), "p"); err == nil {
		t.Fatal("first Get: want an error")
	}
	mustGet(t, r)
}

func TestReader_EmptyNameIsAnError(t *testing.T) {
	r, calls := countingReader(0)
	if _, err := r.Get(context.Background(), ""); err == nil {
		t.Error("want an error")
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("fetch ran %d times, want 0", n)
	}
}

func TestReader_ConcurrentFirstReads(t *testing.T) {
	r, calls := countingReader(0)
	fetch := r.fetch
	// The read is slowed down so that the other callers arrive while it is still running.
	r.fetch = func(ctx context.Context, name string) (string, error) {
		time.Sleep(20 * time.Millisecond)
		return fetch(ctx, name)
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { mustGet(t, r) })
	}
	wg.Wait()

	if n := calls.Load(); n != 1 {
		t.Errorf("fetch ran %d times, want 1", n)
	}
}
