package trackersync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Settle is how long after an earlier push's intent a retry with no
// search hit waits before it creates, so the tracker's search index can catch
// up with an issue that push made.
const Settle = 2 * time.Minute

// errPushBusy means another push holds the task's lock.
var errPushBusy = errors.New("another push of this task is under way")

// Lock is a kernel advisory lock on one task's push lock file. The file
// is never deleted; the kernel drops the lock when the holder closes it or dies.
type Lock struct{ f *os.File }

// tryPushLock takes the lock for task without waiting: errPushBusy when
// another holder has it.
func tryPushLock(ctx context.Context, commonDir func(context.Context) (string, error), task string) (*Lock, error) {
	common, err := commonDir(ctx)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(common, "rig", "push")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return TryLockAt(filepath.Join(dir, task+".lock"))
}

// TryLockAt takes the lock file at path without waiting.
func TryLockAt(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("opening %s: %w", path, err)
		}
		return nil, err
	}
	if err := pushLockFileNB(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errPushBusy) {
			return nil, err
		}
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return &Lock{f: f}, nil
}

// Release unlocks and closes. The file stays.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	pushUnlockFile(l.f)
	_ = l.f.Close()
	l.f = nil
}
