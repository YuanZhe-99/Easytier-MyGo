package cores

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// extractMSI runs an administrative installation (`msiexec /a`), which
// copies the package's files into dir and installs nothing.
// Notes: msiexec parses its own command line, so the quoted
// TARGETDIR="…" form is written as is (Go's quoting would wrap the whole
// argument).
func extractMSI(msi, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(os.Getenv("SystemRoot"), "System32", "msiexec.exe")
	cmd := exec.Command(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`"%s" /a "%s" /qn TARGETDIR="%s"`, bin, msi, dir),
	}
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1618 {
			return fmt.Errorf("msiexec: another installation is in progress; try again when it ends")
		}
		return fmt.Errorf("msiexec /a: %w", err)
	}
	return nil
}
