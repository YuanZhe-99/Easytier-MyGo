//go:build !windows

package cores

import "errors"

// extractMSI is Windows-only: an MSI is never the package of another
// platform.
func extractMSI(msi, dir string) error {
	return errors.New("MSI packages can only be unpacked on Windows")
}
