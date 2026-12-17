//go:build unix && !aix

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func tryFileLock(path string) (release func(), acquired bool, err error) {
	lockPath := path + ".lock"

	if mkErr := os.MkdirAll(filepath.Dir(lockPath), 0o700); mkErr != nil {
		return func() {}, true, fmt.Errorf("creating lock directory: %w", mkErr)
	}

	f, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if openErr != nil {
		return func() {}, true, fmt.Errorf("opening lock file: %w", openErr)
	}

	if flockErr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); flockErr != nil {
		if errors.Is(flockErr, unix.EWOULDBLOCK) || errors.Is(flockErr, unix.EAGAIN) {
			_ = f.Close()

			return nil, false, nil
		}

		return func() { _ = f.Close() }, true, fmt.Errorf("locking credentials file: %w", flockErr)
	}

	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, true, nil
}
