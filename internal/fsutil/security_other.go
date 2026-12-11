//go:build !unix && !windows

package fsutil

import (
	"errors"
	"os"
)

func openRegularNoFollow(path string) (*os.File, error) { return os.Open(path) }

func ResolveRealPath(path string) (string, error) { return path, nil }

func IsReparseOrSymlink(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

func SystemBin(name string) (string, error) {
	return "", errors.New("system binary lookup unsupported on this platform")
}

func TrustedPATH() string { return "" }

func HardenDLLSearchOrder() {}

func VerifyAdminOnlyPath(string, bool) error {
	return errors.New("admin path verification unsupported on this platform")
}

func VerifyNonWorldOrGroupWritable(string) error { return nil }
