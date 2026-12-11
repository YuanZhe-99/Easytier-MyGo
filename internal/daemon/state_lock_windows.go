//go:build windows

package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// lockState holds an exclusive handle on <dir>\owner.lock (share mode 0) so
// two daemon processes never race on the same Windows state directory, while
// refusing reparse points (symlinks or NTFS junctions).
func lockState(dir string) (func(), error) {
	if rp, err := fsutil.IsReparseOrSymlink(dir); err != nil {
		return nil, err
	} else if rp {
		return nil, fmt.Errorf("state directory %s: %w", dir, fsutil.ErrSymlink)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, "owner.lock")
	p, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, // exclusive: no concurrent readers or writers
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("state directory already owned or cannot be locked: %w", err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("state ownership lock: %w", fsutil.ErrSymlink)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return nil, errors.New("state ownership lock must be a regular file")
	}
	return func() { _ = windows.CloseHandle(h) }, nil
}
