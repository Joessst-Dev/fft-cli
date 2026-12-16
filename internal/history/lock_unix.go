//go:build unix

package history

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Joessst-Dev/fft-cli/internal/atomicfile"
)

// tryLock takes an exclusive advisory lock on path, trying until wait has passed.
// The lock is not held, and there is no error, when another process kept it
// throughout.
func tryLock(path string, wait time.Duration) (fileLock, error) {
	// O_NOFOLLOW, so that a symlink planted at the lock's path cannot have fft
	// create, or lock, a file elsewhere. os.OpenFile adds O_CLOEXEC itself.
	lockFile, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, atomicfile.FileMode)
	if errors.Is(err, unix.ELOOP) {
		return fileLock{}, fmt.Errorf("%s: %w", path, errNotRegular)
	}
	if err != nil {
		return fileLock{}, err
	}

	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(lockFile.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return fileLock{held: true, release: func() {
				// Closing the descriptor releases the lock whatever Flock would say.
				_ = unix.Flock(int(lockFile.Fd()), unix.LOCK_UN)
				_ = lockFile.Close()
			}}, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			return fileLock{}, giveUpLock(err, lockFile)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// giveUpLock closes the lock file once trying has stopped. Another process keeping
// the lock is not an error; anything else flock answered is.
func giveUpLock(lockErr error, lockFile *os.File) error {
	closeErr := lockFile.Close()
	if errors.Is(lockErr, unix.EWOULDBLOCK) {
		return closeErr
	}
	return errors.Join(fmt.Errorf("flock: %w", lockErr), closeErr)
}
