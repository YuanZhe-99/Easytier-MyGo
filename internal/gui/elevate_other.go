//go:build !windows

package gui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// runPrivilegedCmd runs `svc helper <args>` with administrator rights
// through osascript (macOS) or pkexec (Linux), bounded by ctx.
func runPrivilegedCmd(ctx context.Context, _ uintptr, svc string, args []string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		quoted := []string{shellQuote(svc), "helper"}
		for _, a := range args {
			quoted = append(quoted, shellQuote(a))
		}
		script := fmt.Sprintf("do shell script %q with administrator privileges", strings.Join(quoted, " "))
		cmd = exec.CommandContext(ctx, "osascript", "-e", script)
	default:
		pkexec, err := exec.LookPath("pkexec")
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
