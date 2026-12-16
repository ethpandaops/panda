//go:build !unix || aix

package cli

import "golang.org/x/crypto/ssh"

func forwardTerminalResizes(int, *ssh.Session) func() {
	return func() {}
}

func lockFile(string, bool) (func(), bool, error) {
	return func() {}, true, nil
}
