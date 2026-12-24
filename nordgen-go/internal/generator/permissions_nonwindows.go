//go:build !windows

package generator

import "os"

func createDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil {
		return err
	}
	return secureOutputRoot(path)
}

func secureOutputRoot(path string) error {
	return os.Chmod(path, 0700)
}
