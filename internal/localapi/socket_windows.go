package localapi

import (
	"os"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// secureSocket sets a Protected Explicit DACL on a Windows helper socket via
// Win32 SetNamedSecurityInfo (no icacls subprocess), granting connect access
// only to SYSTEM, Administrators, and the authorized WriteSIDs (operator), or
// BUILTIN\Users only when AllowOthersRead is set or no WriteSIDs are configured.
func secureSocket(path string, mode os.FileMode, _ int, authz Authorizer) error {
	if mode&0o006 == 0 {
		return nil
	}
	allowUsers := authz.AllowOthersRead || len(authz.WriteSIDs) == 0
	return fsutil.LockDownSocketFile(path, authz.WriteSIDs, allowUsers)
}
