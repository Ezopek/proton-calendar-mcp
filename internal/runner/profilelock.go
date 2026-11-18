package runner

import (
	"context"
	"sync"
	"time"
)

// lockRetry is how often a waiter retries the OS lock.
var lockRetry = 25 * time.Millisecond

// gates holds one slot per Profile lock path: the in-process half of the
// Profile lock. A channel of one stands in for sync.Mutex because a
// waiter must give up when the Tool deadline passes, which a Mutex cannot do.
var gates sync.Map // string -> chan struct{}

// acquireGate takes the in-process gate for key, or returns the context's error
// when it ends first. The returned function releases the gate.
func acquireGate(ctx context.Context, key string) (release func(), err error) {
	v, _ := gates.LoadOrStore(key, make(chan struct{}, 1))
	slot := v.(chan struct{})
	select {
	case slot <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-slot }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
