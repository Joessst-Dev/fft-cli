//go:build windows

package history

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Joessst-Dev/fft-cli/internal/atomicfile"
)

// tryLock takes an exclusive lock on path, trying until wait has passed. The lock
// is not held, and there is no error, when another process kept it throughout.
func tryLock(path string, wait time.Duration) (fileLock, error) {
	// Windows has no O_NOFOLLOW. Looking first narrows, but cannot close, the
	// window in which a link planted at the path would have fft lock a file
	// elsewhere.
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fileLock{}, fmt.Errorf("%s: %w", path, errNotRegular)
	}
	lockFile, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, atomicfile.FileMode)
	if err != nil {
		return fileLock{}, err
	}
	handle := windows.Handle(lockFile.Fd())

	deadline := time.Now().Add(wait)
	for {
		overlapped := new(windows.Overlapped)
		err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, overlapped)
		if err == nil {
			return fileLock{held: true, release: func() {
				// Closing the handle releases the lock whatever UnlockFileEx would say.
				_ = windows.UnlockFileEx(handle, 0, 1, 0, overlapped)
				_ = lockFile.Close()
			}}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) || time.Now().After(deadline) {
			return fileLock{}, giveUpLock(err, lockFile)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// giveUpLock closes the lock file once trying has stopped. Another process keeping
// the lock is not an error; anything else LockFileEx answered is.
func giveUpLock(lockErr error, lockFile *os.File) error {
	closeErr := lockFile.Close()
	if errors.Is(lockErr, windows.ERROR_LOCK_VIOLATION) {
		return closeErr
	}
	return errors.Join(fmt.Errorf("LockFileEx: %w", lockErr), closeErr)
}
