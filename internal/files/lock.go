package files

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

const stagingLockShards = 64

var (
	activeStagingKeysMu sync.Mutex
	activeStagingKeys   = map[string]struct{}{}
)

func stagingShardLockName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("shard-%02d.lock", sum[0]%stagingLockShards)
}

// acquireStagingLock guards one logical task/directory key using an in-process
// non-blocking key set plus a fixed set of 64 reused flock shard files inside
// .avda-staging. Shard files are never unlinked, eliminating both lock-file
// accumulation and POSIX flock unlink races.
func acquireStagingLock(stages *os.File, key string, busyErr error) (func(), error) {
	activeStagingKeysMu.Lock()
	if _, busy := activeStagingKeys[key]; busy {
		activeStagingKeysMu.Unlock()
		return nil, busyErr
	}
	activeStagingKeys[key] = struct{}{}
	activeStagingKeysMu.Unlock()

	releaseKey := func() {
		activeStagingKeysMu.Lock()
		delete(activeStagingKeys, key)
		activeStagingKeysMu.Unlock()
	}

	lockName := stagingShardLockName(key)
	lockfd, err := unix.Openat(int(stages.Fd()), lockName, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		releaseKey()
		return nil, err
	}
	if err := unix.Flock(lockfd, unix.LOCK_EX); err != nil {
		_ = unix.Close(lockfd)
		releaseKey()
		return nil, err
	}
	return func() {
		_ = unix.Flock(lockfd, unix.LOCK_UN)
		_ = unix.Close(lockfd)
		releaseKey()
	}, nil
}
