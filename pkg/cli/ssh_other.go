//go:build !unix || aix

package cli

import "errors"

var execSSH = func([]string) error {
	return errors.New("panda ssh needs a Unix system; use 'panda ssh cert' and run ssh yourself")
}

func lockFile(string, bool) (func(), bool, error) {
	return func() {}, true, nil
}
