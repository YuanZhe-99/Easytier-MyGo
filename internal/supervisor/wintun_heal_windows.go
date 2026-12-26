//go:build windows

package supervisor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

const (
	spdrpHardwareID = 0x00000001 // SPDRP_HARDWAREID
	difRemove       = 0x00000005 // DIF_REMOVE
)

// guidDevClassNet is Windows GUID_DEVCLASS_NET ({4d36e972-e325-11ce-bfc1-08002be10318}).
var guidDevClassNet = windows.GUID{
	Data1: 0x4d36e972,
	Data2: 0xe325,
	Data3: 0x11ce,
	Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18},
}

var (
	modSetupAPI                     = windows.NewLazySystemDLL("setupapi.dll")
	procSetupDiGetClassDevsW        = modSetupAPI.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInfo       = modSetupAPI.NewProc("SetupDiEnumDeviceInfo")
	procSetupDiGetDeviceInstanceIdW = modSetupAPI.NewProc("SetupDiGetDeviceInstanceIdW")
	procSetupDiGetDeviceRegPropW    = modSetupAPI.NewProc("SetupDiGetDeviceRegistryPropertyW")
	procSetupDiCallClassInstaller   = modSetupAPI.NewProc("SetupDiCallClassInstaller")
	procSetupDiDestroyDeviceInfo    = modSetupAPI.NewProc("SetupDiDestroyDeviceInfoList")

	modCfgMgr32          = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMGetDevNodeStat = modCfgMgr32.NewProc("CM_Get_DevNode_Status")

	wintunHealMu sync.Mutex
)

// spDevInfoData mirrors Win32 SP_DEVINFO_DATA (32 bytes on 64-bit Windows).
type spDevInfoData struct {
	cbSize    uint32
	classGuid windows.GUID
	devInst   uint32
	reserved  uintptr
}

// HealBrokenWintun removes broken or orphaned Windows Wintun PnP device nodes
// (matched across GUID_DEVCLASS_NET by Hardware ID "Wintun" or SWD\WINTUN\
// instance ID) and, when no healthy active Wintun adapter is running and
// either the wintun service ImagePath is missing or forceDriverStore is true,
// clears corrupt WireGuard LLC wintun.inf DriverStore entries via System32
// pnputil.exe so the next WintunCreateAdapter installs a clean driver.
// Inputs: privileged must be true to perform elevated cleanup; forceDriverStore
// requests DriverStore cleanup after observing a Wintun adapter setup failure.
// Side effects: removes broken Wintun PnP devnodes and (when safe) stale
// DriverStore wintun.inf packages; never touches healthy active Wintun adapters.
func HealBrokenWintun(privileged, forceDriverStore bool, logf func(string, ...any)) {
	if !privileged {
		return
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	wintunHealMu.Lock()
	defer wintunHealMu.Unlock()

	healthyActive, removed := healWintunDevNodes(logf)
	if removed > 0 {
		logf("wintun self-heal: removed %d broken Wintun PnP device node(s)", removed)
	}
	imageMissing := wintunServiceImageMissing(logf)
	if !imageMissing && !forceDriverStore {
		return
	}
	if healthyActive > 0 {
		logf("wintun self-heal: skipping DriverStore cleanup because %d healthy Wintun adapter(s) are active", healthyActive)
		return
	}
	healWintunDriverStore(logf)
}

// healWintunDevNodes enumerates all present and non-present devices in
// GUID_DEVCLASS_NET, counts healthy active Wintun adapters, and removes any
// broken/phantom Wintun device nodes via DIF_REMOVE.
func healWintunDevNodes(logf func(string, ...any)) (healthyActive, removed int) {
	hDevInfo, _, _ := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&guidDevClassNet)),
		0,
		0,
		0, // include both present and non-present (phantom) Network-class devnodes
	)
	if hDevInfo == 0 || hDevInfo == uintptr(windows.InvalidHandle) {
		return 0, 0
	}
	defer procSetupDiDestroyDeviceInfo.Call(hDevInfo)

	for idx := uint32(0); ; idx++ {
		var devData spDevInfoData
		devData.cbSize = uint32(unsafe.Sizeof(devData))
		ok, _, _ := procSetupDiEnumDeviceInfo.Call(
			hDevInfo,
			uintptr(idx),
			uintptr(unsafe.Pointer(&devData)),
		)
		if ok == 0 {
			break
		}
		instanceID := getDeviceInstanceID(hDevInfo, &devData)
		hwIDs := getDeviceHardwareIDs(hDevInfo, &devData)
		if !isWintunDevice(instanceID, hwIDs) {
			continue
		}
		var status, problem uint32
		cr, _, _ := procCMGetDevNodeStat.Call(
			uintptr(unsafe.Pointer(&status)),
			uintptr(unsafe.Pointer(&problem)),
			uintptr(devData.devInst),
			0,
		)
		switch classifyWintunDevNode(instanceID, hwIDs, uint32(cr), status, problem) {
		case wintunNodeHealthyActive:
			healthyActive++
		case wintunNodeBroken:
			r, _, callErr := procSetupDiCallClassInstaller.Call(
				uintptr(difRemove),
				hDevInfo,
				uintptr(unsafe.Pointer(&devData)),
			)
			if r != 0 {
				removed++
				logf("wintun self-heal: removed broken devnode %s (cr=0x%x status=0x%x problem=0x%x)", instanceID, uint32(cr), status, problem)
			} else {
				logf("wintun self-heal: failed to remove devnode %s: %v", instanceID, callErr)
			}
		}
	}
	return healthyActive, removed
}

func getDeviceInstanceID(hDevInfo uintptr, devData *spDevInfoData) string {
	var reqChars uint32
	_, _, _ = procSetupDiGetDeviceInstanceIdW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devData)),
		0,
		0,
		uintptr(unsafe.Pointer(&reqChars)),
	)
	if reqChars == 0 || reqChars > 4096 {
		return ""
	}
	buf := make([]uint16, reqChars)
	r, _, _ := procSetupDiGetDeviceInstanceIdW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devData)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(reqChars),
		0,
	)
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func getDeviceHardwareIDs(hDevInfo uintptr, devData *spDevInfoData) []string {
	var regType, reqBytes uint32
	_, _, _ = procSetupDiGetDeviceRegPropW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devData)),
		uintptr(spdrpHardwareID),
		uintptr(unsafe.Pointer(&regType)),
		0,
		0,
		uintptr(unsafe.Pointer(&reqBytes)),
	)
	if reqBytes < 2 || reqBytes > 65536 {
		return nil
	}
	buf := make([]uint16, (reqBytes+1)/2)
	r, _, _ := procSetupDiGetDeviceRegPropW.Call(
		hDevInfo,
		uintptr(unsafe.Pointer(devData)),
		uintptr(spdrpHardwareID),
		uintptr(unsafe.Pointer(&regType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		0,
	)
	if r == 0 {
		return nil
	}
	return parseUTF16MultiSZ(buf)
}

func parseUTF16MultiSZ(buf []uint16) []string {
	var out []string
	start := 0
	for i, c := range buf {
		if c != 0 {
			continue
		}
		if i == start {
			break
		}
		out = append(out, windows.UTF16ToString(buf[start:i]))
		start = i + 1
	}
	if start < len(buf) && buf[start] != 0 {
		out = append(out, windows.UTF16ToString(buf[start:]))
	}
	return out
}

// wintunServiceImageMissing checks HKLM\SYSTEM\CurrentControlSet\Services\wintun
// ImagePath and reports true when the service exists but its backing .sys file
// no longer exists on disk (causing NTSTATUS 0xC00002F0 / Win32 ERROR_FILE_NOT_FOUND).
func wintunServiceImageMissing(logf func(string, ...any)) bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\wintun`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("ImagePath")
	if err != nil || raw == "" {
		return false
	}
	winDir, err := windows.GetWindowsDirectory()
	if err != nil || winDir == "" {
		return false
	}
	resolved := resolveWindowsServiceImagePath(raw, winDir)
	if resolved == "" {
		return false
	}
	if _, err := os.Stat(resolved); errors.Is(err, os.ErrNotExist) {
		logf("wintun self-heal: wintun service ImagePath missing on disk (%s)", resolved)
		return true
	}
	return false
}

// healWintunDriverStore invokes System32 pnputil.exe to enumerate and uninstall
// strictly WireGuard LLC's wintun.inf DriverStore packages so the next
// WintunCreateAdapter extracts and installs a clean driver copy.
func healWintunDriverStore(logf func(string, ...any)) {
	bin, err := fsutil.SystemBin("pnputil")
	if err != nil {
		logf("wintun self-heal: locate pnputil: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "/enum-drivers")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	if err != nil {
		logf("wintun self-heal: pnputil /enum-drivers: %v", err)
		return
	}
	oems := parsePnputilWintunOEMs(string(out))
	if len(oems) == 0 {
		return
	}
	for _, oem := range oems {
		dctx, dcancel := context.WithTimeout(context.Background(), 15*time.Second)
		del := exec.CommandContext(dctx, bin, "/delete-driver", oem, "/uninstall")
		del.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
		dout, derr := del.CombinedOutput()
		dcancel()
		if derr != nil {
			logf("wintun self-heal: pnputil /delete-driver %s /uninstall failed: %v (%s)", oem, derr, ScrubDetail(string(dout)))
		} else {
			logf("wintun self-heal: removed stale DriverStore package %s (wintun.inf)", oem)
		}
	}
}
