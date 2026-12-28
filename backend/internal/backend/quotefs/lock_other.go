//go:build !unix

package quotefs

import (
	"path/filepath"
	"sync"
)

type pathLock struct {
	mu   sync.Mutex
	refs int
}

var (
	memLocksMu sync.Mutex
	memLocks   = map[string]*pathLock{}
)

func lockPartition(lockPath string) (func(), error) {
	key := filepath.Clean(lockPath)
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
	}, nil
}
