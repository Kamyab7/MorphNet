//go:build !windows

package clientconfig

import "os"

func secureDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}
func secureFile(path string) error        { return os.Chmod(path, 0600) }
func replaceConfig(from, to string) error { return os.Rename(from, to) }
