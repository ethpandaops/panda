//go:build unix && !aix

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func forwardTerminalResizes(fd int, session *ssh.Session) func() {
	resized := make(chan os.Signal, 1)
	done := make(chan struct{})

	signal.Notify(resized, unix.SIGWINCH)

	go func() {
		for {
			select {
			case <-done:
				return
			case <-resized:
				if width, height, err := term.GetSize(fd); err == nil {
					_ = session.WindowChange(height, width)
				}
			}
		}
	}()

	return func() {
		signal.Stop(resized)
		close(done)
	}
}

func lockFile(path string, wait bool) (func(), bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("opening lock %s: %w", path, err)
	}

	how := unix.LOCK_EX
	if !wait {
		how |= unix.LOCK_NB
	}

	if err := unix.Flock(int(f.Fd()), how); err != nil {
		_ = f.Close()

		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, false, nil
		}

		return nil, false, fmt.Errorf("locking %s: %w", path, err)
	}

	return func() { _ = f.Close() }, true, nil
}
