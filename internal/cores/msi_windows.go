package cores

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// extractMSI runs an administrative installation (`msiexec /a`), which
// copies the package's files into dir and installs nothing.
// Notes: msiexec parses its own command line, so the quoted
// TARGETDIR="…" form is written as is (Go's quoting would wrap the whole
// argument); paths are checked for quotes/control chars and msiexec.exe is
// resolved strictly from GetSystemDirectory (never os.Getenv("SystemRoot")).
func extractMSI(msi, dir string) error {
	if strings.ContainsAny(msi, "\"\r\n") || strings.ContainsAny(dir, "\"\r\n") {
		return fmt.Errorf("msiexec: unsafe characters in path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	bin, err := fsutil.SystemBin("msiexec")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
		CmdLine:       fmt.Sprintf(`"%s" /a "%s" /qn TARGETDIR="%s"`, bin, msi, dir),
	}
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1618 {
			return fmt.Errorf("msiexec: another installation is in progress; try again when it ends")
		}
		return fmt.Errorf("msiexec /a: %w", err)
	}
	return nil
}
