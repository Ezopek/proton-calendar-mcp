//go:build unix

package backendlock

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a FIFO for reading blocks until a writer appears, so a gate that
// opened whatever it was pointed at could hang. A non-regular file must be
// rejected without being opened, and the probe must not run.
func TestNonRegularFileIsRejectedWithoutBlocking(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "proton")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	probe := &fakeProbe{version: lockedVersion}
	g := newGate(goodBinary, probe)
	done := make(chan Result, 1)
	go func() {
		r, _ := g.Check(context.Background(), fifo)
		done <- r
	}()
	select {
	case r := <-done:
		wantFail(t, r, ReasonBackendUnreadable)
		if len(probe.paths) != 0 {
			t.Fatalf("a non-regular file must not be probed, got %v", probe.paths)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the gate blocked on a FIFO: it must reject non-regular files before opening them")
	}
}
