package chromium

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

type profileLease struct {
	file *os.File
	dir  string
	once sync.Once
	err  error
}

func acquireProfile(profileDir string) (*profileLease, error) {
	if profileDir == "" {
		return nil, ErrInvalidConfig
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, ErrInvalidConfig
	}
	canonical, err := filepath.EvalSymlinks(profileDir)
	if err != nil {
		return nil, ErrInvalidConfig
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil || canonical == string(filepath.Separator) {
		return nil, ErrInvalidConfig
	}
	if err = verifyProfileOwner(canonical); err != nil {
		return nil, err
	}
	if err = verifyProfileMarker(canonical); err != nil {
		return nil, err
	}

	lockPath := filepath.Join(canonical, profileLockName)
	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, ErrInvalidConfig
	}
	lockFile := os.NewFile(uintptr(fd), lockPath)
	cleanup := func() { _ = lockFile.Close() }
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != uint32(os.Geteuid()) {
		cleanup()
		return nil, ErrProfileNotOwned
	}
	if err = unix.Fchmod(fd, 0o600); err != nil {
		cleanup()
		return nil, ErrInvalidConfig
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		cleanup()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrProfileInUse
		}
		return nil, ErrInvalidConfig
	}

	lease := &profileLease{file: lockFile, dir: canonical}
	if err = verifyProfileMarker(canonical); err != nil {
		_ = lease.Close()
		return nil, err
	}
	if err = os.Chmod(canonical, 0o700); err != nil {
		_ = lease.Close()
		return nil, ErrInvalidConfig
	}
	if err = createProfileMarker(canonical); err != nil {
		_ = lease.Close()
		return nil, err
	}
	return lease, nil
}

func verifyProfileOwner(profileDir string) error {
	var stat unix.Stat_t
	if err := unix.Stat(profileDir, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Geteuid()) {
		return ErrProfileNotOwned
	}
	return nil
}

func verifyProfileMarker(profileDir string) error {
	markerPath := filepath.Join(profileDir, profileMarkerName)
	info, err := os.Lstat(markerPath)
	if errors.Is(err, os.ErrNotExist) {
		entries, readErr := os.ReadDir(profileDir)
		if readErr != nil {
			return ErrInvalidConfig
		}
		for _, entry := range entries {
			if entry.Name() != profileLockName {
				return ErrProfileNotOwned
			}
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return ErrProfileNotOwned
	}
	var stat unix.Stat_t
	if unix.Lstat(markerPath, &stat) != nil || stat.Uid != uint32(os.Geteuid()) {
		return ErrProfileNotOwned
	}
	contents, err := os.ReadFile(markerPath)
	if err != nil || string(contents) != profileMarkerContents {
		return ErrProfileNotOwned
	}
	return nil
}

// ClearProfile removes Chromium's persisted JavDB state only when this
// package's ownership marker is present and its cross-process flock can be
// acquired. The marker and lock inode are retained so the path remains owned
// and later Open calls cannot race against a newly-created lock file.
func ClearProfile(profileDir string) error {
	if profileDir == "" {
		return ErrInvalidConfig
	}
	canonical, err := filepath.EvalSymlinks(profileDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return ErrProfileNotOwned
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil || canonical == string(filepath.Separator) {
		return ErrInvalidConfig
	}
	if err := verifyProfileOwner(canonical); err != nil {
		return err
	}
	if err := verifyOwnedProfileMarker(canonical); err != nil {
		return err
	}

	lockPath := filepath.Join(canonical, profileLockName)
	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return ErrInvalidConfig
	}
	lockFile := os.NewFile(uintptr(fd), lockPath)
	defer lockFile.Close()
	var lockStat unix.Stat_t
	if err := unix.Fstat(fd, &lockStat); err != nil || lockStat.Mode&unix.S_IFMT != unix.S_IFREG || lockStat.Uid != uint32(os.Geteuid()) {
		return ErrProfileNotOwned
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		return ErrInvalidConfig
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return ErrProfileInUse
		}
		return ErrInvalidConfig
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	// Recheck the marker after obtaining the lock in case another process was
	// clearing or initializing this directory before us.
	if err := verifyOwnedProfileMarker(canonical); err != nil {
		return err
	}
	entries, err := os.ReadDir(canonical)
	if err != nil {
		return ErrInvalidConfig
	}
	for _, entry := range entries {
		if entry.Name() == profileMarkerName || entry.Name() == profileLockName {
			continue
		}
		if err := os.RemoveAll(filepath.Join(canonical, entry.Name())); err != nil {
			return ErrInvalidConfig
		}
	}
	return nil
}

func verifyOwnedProfileMarker(profileDir string) error {
	markerPath := filepath.Join(profileDir, profileMarkerName)
	info, err := os.Lstat(markerPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return ErrProfileNotOwned
	}
	var stat unix.Stat_t
	if unix.Lstat(markerPath, &stat) != nil || stat.Uid != uint32(os.Geteuid()) {
		return ErrProfileNotOwned
	}
	contents, err := os.ReadFile(markerPath)
	if err != nil || string(contents) != profileMarkerContents {
		return ErrProfileNotOwned
	}
	return nil
}

func createProfileMarker(profileDir string) error {
	markerPath := filepath.Join(profileDir, profileMarkerName)
	file, err := os.OpenFile(markerPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return verifyProfileMarker(profileDir)
	}
	if err != nil {
		return ErrInvalidConfig
	}
	created := true
	defer func() {
		if created {
			_ = os.Remove(markerPath)
		}
	}()
	if _, err = file.WriteString(profileMarkerContents); err != nil {
		_ = file.Close()
		return ErrInvalidConfig
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return ErrInvalidConfig
	}
	if err = file.Close(); err != nil {
		return ErrInvalidConfig
	}
	created = false
	return nil
}

func (l *profileLease) Close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		if l.file == nil {
			return
		}
		if err := unix.Flock(int(l.file.Fd()), unix.LOCK_UN); err != nil {
			l.err = ErrInvalidConfig
		}
		if err := l.file.Close(); err != nil && l.err == nil {
			l.err = ErrInvalidConfig
		}
	})
	return l.err
}
