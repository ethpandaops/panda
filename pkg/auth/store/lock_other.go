//go:build !unix || aix

package store

func tryFileLock(_ string) (release func(), acquired bool, err error) {
	return func() {}, true, nil
}
