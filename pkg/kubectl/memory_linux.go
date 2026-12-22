package kubectl

import (
	"os"

	"golang.org/x/sys/unix"
)

func memoryFile(name string, data []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}

	file := os.NewFile(uintptr(fd), name)

	if _, err := file.Write(data); err != nil {
		_ = file.Close()

		return nil, err
	}

	return file, nil
}
