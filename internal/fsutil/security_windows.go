//go:build windows

package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// trustedInstallerSID is NT SERVICE\TrustedInstaller.
	trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

	// fileDeleteChild is WinNT FILE_DELETE_CHILD (0x0040).
	fileDeleteChild windows.ACCESS_MASK = 0x00000040

	// fileWriteBits covers any access right allowing modification, creation,
	// deletion, permission alteration, or ownership takeover of a file or directory.
	fileWriteBits windows.ACCESS_MASK = windows.GENERIC_ALL |
		windows.GENERIC_WRITE |
		windows.WRITE_DAC |
		windows.WRITE_OWNER |
		windows.DELETE |
		windows.FILE_WRITE_DATA |
		windows.FILE_APPEND_DATA |
		windows.FILE_WRITE_EA |
		windows.FILE_WRITE_ATTRIBUTES |
		fileDeleteChild

	// ancestorReplaceBits covers rights on a parent directory that would allow
	// a non-admin to delete, rename, or alter permissions of an existing
	// administrator-owned child directory (note: C:\ProgramData and C:\
	// legitimately grant Users/Authenticated Users FILE_ADD_SUBDIRECTORY, so
	// creation bits alone are not blocked on shared ancestor roots).
	ancestorReplaceBits windows.ACCESS_MASK = windows.GENERIC_ALL |
		windows.GENERIC_WRITE |
		windows.WRITE_DAC |
		windows.WRITE_OWNER |
		windows.DELETE |
		fileDeleteChild

	// fileReadExecBits is standard RX access for files and directories.
	fileReadExecBits windows.ACCESS_MASK = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE

	// fileReadWriteBits is standard RW access for AF_UNIX socket connections.
	fileReadWriteBits windows.ACCESS_MASK = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE
)

// openRegularNoFollow opens path without following symlinks or NTFS junctions,
// rejecting reparse points, directories, and non-disk files (pipes/devices).
func openRegularNoFollow(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s", ErrSymlink, path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
	}
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
	}
	return os.NewFile(uintptr(h), path), nil
}

// ResolveRealPath resolves both symbolic links and Windows NTFS directory
// junctions (IO_REPARSE_TAG_MOUNT_POINT) via GetFinalPathNameByHandleW,
// because Go's filepath.EvalSymlinks does not always follow NTFS junctions.
func ResolveRealPath(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		p,
		0, // metadata-only open; succeeds even without read/write data rights
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			res := windows.UTF16ToString(buf[:n])
			// Strip \\?\UNC\ -> \\ and \\?\ -> "" prefixes returned by VOLUME_NAME_DOS.
			if strings.HasPrefix(res, `\\?\UNC\`) {
				res = `\\` + strings.TrimPrefix(res, `\\?\UNC\`)
			} else {
				res = strings.TrimPrefix(res, `\\?\`)
			}
			return filepath.Clean(res), nil
		}
		buf = make([]uint16, n+1)
	}
}

// IsReparseOrSymlink reports whether path carries FILE_ATTRIBUTE_REPARSE_POINT
// (covering both NTFS symbolic links and directory junctions/mount points).
func IsReparseOrSymlink(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// ProgramFilesDir returns the OS Program Files directory via SHGetKnownFolderPath
// so elevated helper commands cannot be redirected by caller environment variables.
func ProgramFilesDir() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
		return p
	}
	return os.Getenv("ProgramFiles")
}

// ProgramDataDir returns the OS ProgramData directory via SHGetKnownFolderPath
// so elevated helper commands cannot be redirected by caller environment variables.
func ProgramDataDir() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
		return p
	}
	return os.Getenv("ProgramData")
}

// SystemDir returns the Windows System32 directory via GetSystemDirectory.
func SystemDir() string {
	if p, err := windows.GetSystemDirectory(); err == nil && p != "" {
		return p
	}
	return filepath.Join(os.Getenv("SystemRoot"), "System32")
}

// SystemBin resolves a Windows system tool strictly inside System32 (or
// System32\WindowsPowerShell\v1.0 for powershell), never consulting PATH or CWD.
func SystemBin(name string) (string, error) {
	if !SafePathComponent(name) {
		return "", fmt.Errorf("invalid system binary name %q", name)
	}
	sys := SystemDir()
	if sys == "" {
		return "", errors.New("Windows system directory unknown")
	}
	lower := strings.ToLower(name)
	var candidate string
	if lower == "powershell" || lower == "powershell.exe" {
		candidate = filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe")
	} else {
		if !strings.HasSuffix(lower, ".exe") {
			name += ".exe"
		}
		candidate = filepath.Join(sys, name)
	}
	fi, err := os.Stat(candidate)
	if err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("system binary %q not found in %s", name, sys)
	}
	return candidate, nil
}

// TrustedPATH returns a fixed Windows system PATH containing only System32,
// System32\WindowsPowerShell\v1.0, and Windows.
func TrustedPATH() string {
	sys := SystemDir()
	return sys + ";" + filepath.Join(sys, "WindowsPowerShell", "v1.0") + ";" + filepath.Dir(sys)
}

var hardenDLLOnce sync.Once

// HardenDLLSearchOrder removes the current working directory from the Windows
// DLL search order for the running process.
func HardenDLLSearchOrder() {
	hardenDLLOnce.Do(func() {
		_ = windows.SetDllDirectory("")
	})
}

// VerifyAdminOnlyPath verifies that path is an absolute non-reparse path whose
// owner and DACL allow modification only by SYSTEM, Administrators, or
// TrustedInstaller, and that no ancestor directory allows non-admins to replace
// or hijack it (or plant sibling files when isDir is false).
func VerifyAdminOnlyPath(path string, isDir bool) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path %q must be absolute", path)
	}
	clean := filepath.Clean(path)
	if strings.HasPrefix(clean, `\\`) {
		return fmt.Errorf("network or device path %q is not allowed", path)
	}
	// Reject reparse points (symlinks or NTFS junctions) on every component.
	chain := pathChain(clean)
	for _, p := range chain {
		rp, err := IsReparseOrSymlink(p)
		if err != nil {
			return err
		}
		if rp {
			return fmt.Errorf("%w: %s", ErrSymlink, p)
		}
	}
	fi, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if isDir && !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", clean)
	}
	if !isDir && !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrNotRegular, clean)
	}
	for i, p := range chain {
		isTarget := i == len(chain)-1
		isImmediateFileParent := !isDir && i == len(chain)-2
		strictWrite := isTarget || isImmediateFileParent
		if err := checkWindowsSecurity(p, strictWrite); err != nil {
			return err
		}
	}
	return nil
}

// VerifyNonWorldOrGroupWritable is a lighter check used when non-elevated;
// on Windows it still rejects reparse points.
func VerifyNonWorldOrGroupWritable(path string) error {
	rp, err := IsReparseOrSymlink(path)
	if err != nil {
		return err
	}
	if rp {
		return fmt.Errorf("%w: %s", ErrSymlink, path)
	}
	return nil
}

// pathChain returns every path prefix from the volume root (e.g. "C:\") down to clean.
func pathChain(clean string) []string {
	var rev []string
	cur := clean
	for {
		rev = append(rev, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	out := make([]string, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

func isTrustedAdminSID(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	if sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return true
	}
	return strings.EqualFold(sid.String(), trustedInstallerSID)
}

func checkWindowsSecurity(path string, strictWrite bool) error {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("read security descriptor of %s: %w", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read owner of %s: %w", path, err)
	}
	if !isTrustedAdminSID(owner) {
		return fmt.Errorf("%s is owned by non-administrator SID %s", path, owner.String())
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read DACL of %s: %w", path, err)
	}
	if dacl == nil {
		return fmt.Errorf("%s has a NULL DACL (world-writable)", path)
	}
	forbidden := ancestorReplaceBits
	if strictWrite {
		forbidden = fileWriteBits
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("read ACE %d of %s: %w", i, path, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if isTrustedAdminSID(sid) {
			continue
		}
		if ace.Mask&forbidden != 0 {
			return fmt.Errorf("%s grants unsafe write access (mask 0x%x) to non-administrator SID %s", path, uint32(ace.Mask), sid.String())
		}
	}
	return nil
}

// LockDownAdminDir sets Owner to Administrators (or SYSTEM when running as
// SYSTEM) and applies a Protected Explicit DACL granting Full Control only to
// SYSTEM and Administrators, plus optional Read/Execute ACEs for extraReadSIDs.
// Inputs: dir is the directory to lock down; extraReadSIDs may name SID strings
// (e.g. OperatorSID or "S-1-5-32-545") granted RX; inheritExtra controls whether
// those RX ACEs inherit to children; recursive also locks down every existing
// descendant under dir.
// Returns: ErrSymlink if dir or any visited descendant is a reparse point.
// Side effects: enables SeTakeOwnershipPrivilege if needed, takes ownership,
// and replaces DACLs natively via SetNamedSecurityInfo (no icacls subprocess).
func LockDownAdminDir(dir string, extraReadSIDs []string, inheritExtra, recursive bool) error {
	clean := filepath.Clean(dir)
	rp, err := IsReparseOrSymlink(clean)
	if err != nil {
		return err
	}
	if rp {
		return fmt.Errorf("%w: %s", ErrSymlink, clean)
	}
	ownerSID, dacl, err := buildAdminDirACL(extraReadSIDs, inheritExtra)
	if err != nil {
		return err
	}
	_ = enablePrivilege("SeTakeOwnershipPrivilege")
	if err := applyOwnerAndDACL(clean, ownerSID, dacl); err != nil {
		return err
	}
	if !recursive {
		return nil
	}
	// Recursively walk without following reparse points and lock down every entry.
	return lockDownTree(clean, ownerSID, dacl)
}

// lockDownTree applies ownerSID and dacl to every existing non-reparse child
// under dir, refusing any reparse point (junction or symlink).
func lockDownTree(dir string, ownerSID *windows.SID, dacl *windows.ACL) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, de := range entries {
		p := filepath.Join(dir, de.Name())
		rp, err := IsReparseOrSymlink(p)
		if err != nil {
			return err
		}
		if rp {
			return fmt.Errorf("%w: %s", ErrSymlink, p)
		}
		if err := applyOwnerAndDACL(p, ownerSID, dacl); err != nil {
			return err
		}
		if de.IsDir() {
			if err := lockDownTree(p, ownerSID, dacl); err != nil {
				return err
			}
		}
	}
	return nil
}

// LockDownSocketFile sets a Protected Explicit DACL on a Windows AF_UNIX socket
// file, granting Full Control to SYSTEM and Administrators and Read/Write only
// to writeSIDs (plus BUILTIN\Users only when allowUsers is true).
// Notes: Windows AF_UNIX socket files carry IO_REPARSE_TAG_AF_UNIX (which
// os.Lstat surfaces as os.ModeSocket), so we verify ModeSocket and non-symlink
// on the file itself and reject any reparse point on its parent directory.
func LockDownSocketFile(path string, writeSIDs []string, allowUsers bool) error {
	clean := filepath.Clean(path)
	dirRP, err := IsReparseOrSymlink(filepath.Dir(clean))
	if err != nil {
		return err
	}
	if dirRP {
		return fmt.Errorf("%w: %s", ErrSymlink, filepath.Dir(clean))
	}
	fi, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Type() != os.ModeSocket {
		return fmt.Errorf("%w: %s is not a socket", ErrSymlink, clean)
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	adminsSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sysSID)},
		},
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(adminsSID)},
		},
	}
	for _, s := range writeSIDs {
		if s == "" {
			continue
		}
		sid, err := windows.StringToSid(s)
		if err != nil {
			return fmt.Errorf("invalid SID %q: %w", s, err)
		}
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileReadWriteBits,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)},
		})
	}
	if allowUsers {
		usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
		if err != nil {
			return err
		}
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileReadWriteBits,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(usersSID)},
		})
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("build socket ACL: %w", err)
	}
	return windows.SetNamedSecurityInfo(
		clean,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}

func buildAdminDirACL(extraReadSIDs []string, inheritExtra bool) (*windows.SID, *windows.ACL, error) {
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, nil, err
	}
	adminsSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, nil, err
	}
	ownerSID := adminsSID
	if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && u.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		ownerSID = sysSID
	}
	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sysSID)},
		},
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(adminsSID)},
		},
	}
	extraInherit := uint32(windows.NO_INHERITANCE)
	if inheritExtra {
		extraInherit = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	for _, s := range extraReadSIDs {
		if s == "" {
			continue
		}
		sid, err := windows.StringToSid(s)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid SID %q: %w", s, err)
		}
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileReadExecBits,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       extraInherit,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)},
		})
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build ACL: %w", err)
	}
	return ownerSID, dacl, nil
}

func applyOwnerAndDACL(path string, ownerSID *windows.SID, dacl *windows.ACL) error {
	// Set owner first (succeeds under SeTakeOwnershipPrivilege even if a
	// pre-created directory stripped Administrators from its DACL).
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
		ownerSID, nil, nil, nil,
	); err != nil {
		return fmt.Errorf("set owner on %s: %w", path, err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	); err != nil {
		return fmt.Errorf("set DACL on %s: %w", path, err)
	}
	return nil
}

func enablePrivilege(name string) error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return err
	}
	defer tok.Close()
	var luid windows.LUID
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if err := windows.LookupPrivilegeValue(nil, p, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{
			{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED},
		},
	}
	return windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil)
}

// Keep unused fs import out of compiler complaints if needed.
var _ fs.FileMode
