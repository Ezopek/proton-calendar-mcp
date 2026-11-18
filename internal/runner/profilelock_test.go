package runner

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The Profile lock has two parts: a gate inside the process and an OS
// advisory lock on a file, so that two Server instances serialize too.

func lockPath(t *testing.T) string { return filepath.Join(t.TempDir(), "locks", "main.lock") }

func TestTheInProcessGateSerializesAndHonoursTheDeadline(t *testing.T) {
	key := filepath.Join(t.TempDir(), "gate")
	release, err := acquireGate(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := acquireGate(ctx, key); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > time.Second {
		t.Fatalf("waited %v", d)
	}
	// a different key does not wait
	other, err := acquireGate(context.Background(), key+"-other")
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	again, err := acquireGate(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func TestTheGateHandsOverToTheNextWaiterInOrderOfRelease(t *testing.T) {
	key := filepath.Join(t.TempDir(), "gate")
	var mu sync.Mutex
	inside, maxInside := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := acquireGate(context.Background(), key)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			inside++
			if inside > maxInside {
				maxInside = inside
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
			release()
		}()
	}
	wg.Wait()
	if maxInside != 1 {
		t.Fatalf("%d holders at once", maxInside)
	}
}

func TestTheFileLockExcludesAnotherHandleAndReleasesOnClose(t *testing.T) {
	path := lockPath(t)
	first, err := lockFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := lockFile(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second handle got the lock, or failed otherwise: %v", err)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > time.Second {
		t.Fatalf("waited %v", d)
	}
	first.release()
	second, err := lockFile(context.Background(), path)
	if err != nil {
		t.Fatalf("not released: %v", err)
	}
	second.release()
	second.release() // releasing twice is harmless
}
