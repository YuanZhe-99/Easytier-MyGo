//go:build !windows

package gui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// appleScriptString formats s as an AppleScript double-quoted string literal,
// escaping only backslash and double-quote (and rejecting NUL/control chars).
func appleScriptString(s string) (string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", errors.New("argument contains disallowed control characters")
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`, nil
}

// runPrivilegedCmd runs `svc helper <args>` with administrator rights
// through osascript (macOS) or pkexec (Linux), bounded by ctx.
func runPrivilegedCmd(ctx context.Context, _ uintptr, svc string, args []string, _ bool) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		osascript, err := fsutil.SystemBin("osascript")
		if err != nil {
			return err
		}
		quoted := []string{shellQuote(svc), "helper"}
		for _, a := range args {
			quoted = append(quoted, shellQuote(a))
		}
		lit, err := appleScriptString(strings.Join(quoted, " "))
		if err != nil {
			return err
		}
		script := fmt.Sprintf("do shell script %s with administrator privileges", lit)
		cmd = exec.CommandContext(ctx, osascript, "-e", script)
	default:
		pkexec, err := fsutil.SystemBin("pkexec")
		if err != nil {
			return errors.New(L.ErrorNoPkexec())
		}
		cmd = exec.CommandContext(ctx, pkexec, append([]string{svc, "helper"}, args...)...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(string(out))
		if ee, ok := err.(*exec.ExitError); ok && runtime.GOOS == "linux" && (ee.ExitCode() == 126 || ee.ExitCode() == 127) {
			return errors.New(L.ErrorAuthCancelled())
		}
		if strings.Contains(msg, "User canceled") || strings.Contains(msg, "-128") || strings.Contains(msg, "canceled by the user") {
			return errors.New(L.ErrorAuthCancelled())
		}
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}
