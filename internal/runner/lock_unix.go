//go:build !windows

package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// fileLock is an exclusive advisory lock on a file (flock(2)). It is taken with
// the system call itself, not through a library, because the design requires the
// open lock file to be handed to each child (ExtraFiles): a flock belongs to
// the open file description, so the lock lasts until the Server and every child
// have closed it, and a Server killed while its child runs does not free the
// Profile. A library that keeps its handle private cannot do that.
type fileLock struct {
	f    *os.File
	once sync.Once
}

// lockFile opens path (creating its directory 0700 and the file 0600) and takes
// the exclusive lock, retrying until ctx ends. A fresh handle per call.
func lockFile(ctx context.Context, path string) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return &fileLock{f: f}, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockRetry):
		}
	}
}

// inherited is what a child is started with, so that it holds the lock too.
func (l *fileLock) inherited() []*os.File { return []*os.File{l.f} }

// release closes this handle. It does not unlock: a child that inherited the
// file still holds the lock until it exits.
func (l *fileLock) release() {
	l.once.Do(func() { _ = l.f.Close() })
}
