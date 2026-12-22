//go:build !linux

package kubectl

import (
	"errors"
	"os"
)

func memoryFile(string, []byte) (*os.File, error) {
	return nil, errors.New("this needs Linux")
}
