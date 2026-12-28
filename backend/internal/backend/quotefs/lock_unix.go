//go:build unix

package quotefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

type pathLock struct {
	mu   sync.Mutex
	refs int
}

var (
	memLocksMu sync.Mutex
	memLocks   = map[string]*pathLock{}
)

func acquireMemLock(key string) func() {
	memLocksMu.Lock()
	lock, ok := memLocks[key]
	if !ok {
		lock = &pathLock{}
		memLocks[key] = lock
	}
	lock.refs++
	memLocksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		memLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(memLocks, key)
		}
		memLocksMu.Unlock()
	}
}

// lockPartition serializes read-modify-write updates to one month partition
// across both goroutines in this process and separate OS processes sharing the
// same QUOTES_DIR. Lock files live in a dedicated .locks subtree and are never
// unlinked, avoiding the classic flock unlink race.
func lockPartition(lockPath string) (func(), error) {
	key := filepath.Clean(lockPath)
	memUnlock := acquireMemLock(key)

	dir := filepath.Dir(key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		memUnlock()
		return nil, fmt.Errorf("quotefs: каталог блокировок %s: %w", dir, err)
	}
	f, err := os.OpenFile(key, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		memUnlock()
		return nil, fmt.Errorf("quotefs: файл блокировки %s: %w", key, err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		memUnlock()
		return nil, fmt.Errorf("quotefs: flock %s: %w", key, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		memUnlock()
	}, nil
}
