//go:build !windows

package cli

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func forwardTerminalResizes(fd int, session *ssh.Session) func() {
	resized := make(chan os.Signal, 1)
	done := make(chan struct{})

	signal.Notify(resized, syscall.SIGWINCH)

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
