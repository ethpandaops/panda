package cli

import "golang.org/x/crypto/ssh"

func forwardTerminalResizes(int, *ssh.Session) func() {
	return func() {}
}
