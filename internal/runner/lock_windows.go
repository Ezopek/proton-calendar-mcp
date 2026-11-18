//go:build windows

package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/gofrs/flock"
)

// fileLock is the Windows form of the Profile lock: LockFileEx through
// gofrs/flock. Windows has no ExtraFiles, so a child does not inherit it and a
// Server killed while its child runs releases the Profile (only Linux passes the lock
// to a child).
type fileLock struct {
	l    *flock.Flock
	once sync.Once
}

func lockFile(ctx context.Context, path string) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := flock.New(path)
	ok, err := l.TryLockContext(ctx, lockRetry)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ctx.Err()
	}
	return &fileLock{l: l}, nil
}

func (l *fileLock) inherited() []*os.File { return nil }

func (l *fileLock) release() { l.once.Do(func() { _ = l.l.Unlock() }) }
