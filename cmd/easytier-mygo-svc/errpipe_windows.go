//go:build windows

package main

import (
	"strings"

	"golang.org/x/sys/windows"
)

const errPipePrefix = `\\.\pipe\easytier-mygo-err-`

// isValidErrPipeID reports whether s is a 32-character lowercase hex token
// safe to append to the fixed Windows named-pipe prefix.
func isValidErrPipeID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// writeErrPipe sends a short sanitized error message back to the unelevated
// GUI over its single-use Windows named pipe so UAC failures report the real
// cause instead of a bare exit code.
// Notes: strictly opens \\.\pipe\easytier-mygo-err-<hex32>, never touching the
// filesystem.
func writeErrPipe(id string, err error) {
	if err == nil || !isValidErrPipeID(id) {
		return
	}
	p, perr := windows.UTF16PtrFromString(errPipePrefix + id)
	if perr != nil {
		return
	}
	h, cerr := windows.CreateFile(
		p,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS,
		0,
	)
	if cerr != nil {
		return
	}
	defer windows.CloseHandle(h)
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 2048 {
		msg = msg[:2048]
	}
	if msg == "" {
		return
	}
	var written uint32
	_ = windows.WriteFile(h, []byte(msg), &written, nil)
}
