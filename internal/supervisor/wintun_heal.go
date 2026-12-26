package supervisor

import (
	"regexp"
	"slices"
	"strings"
)

// Windows Configuration Manager status flags and problem codes used by the
// cross-platform Wintun device classifier.
const (
	cmCRSuccess       uint32 = 0x00000000 // CR_SUCCESS
	cmCRNoSuchDevnode uint32 = 0x0000000D // CR_NO_SUCH_DEVNODE

	dnStarted    uint32 = 0x00000008 // DN_STARTED
	dnHasProblem uint32 = 0x00000400 // DN_HAS_PROBLEM

	cmProbFailedStart   uint32 = 0x0000000A // CM_PROB_FAILED_START (10)
	cmProbDisabled      uint32 = 0x00000016 // CM_PROB_DISABLED (22)
	cmProbFailedInstall uint32 = 0x0000001C // CM_PROB_FAILED_INSTALL (28)
	cmProbFailedAdd     uint32 = 0x0000001F // CM_PROB_FAILED_ADD (31)
	cmProbPhantom       uint32 = 0x0000002D // CM_PROB_PHANTOM (45)
)

// wintunNodeClass classifies a Windows Network-class PnP devnode for Wintun
// self-healing without disturbing healthy active adapters.
type wintunNodeClass int

const (
	wintunNodeIgnore wintunNodeClass = iota
	wintunNodeHealthyActive
	wintunNodeBroken
)

// IsWintunSetupError reports whether diagnostic text or an error message
// indicates a Windows Wintun adapter creation / DriverStore setup failure
// (such as problem code 0x1F / ntstatus 0xC00002F0 / ERROR_FILE_NOT_FOUND).
func IsWintunSetupError(text string) bool {
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "wintun: failed to setup adapter") {
		return true
	}
	if strings.Contains(lower, "0xc00002f0") && (strings.Contains(lower, "wintun") || strings.Contains(lower, "adapter") || strings.Contains(lower, "tun")) {
		return true
	}
	if strings.Contains(lower, "failed to create adapter") &&
		(strings.Contains(lower, "wintun") || strings.Contains(lower, "tun device error") || strings.Contains(lower, "create fusion tun")) {
		return true
	}
	if (strings.Contains(lower, "error creating interface") || strings.Contains(lower, "create fusion tun")) &&
		(strings.Contains(lower, "cannot find the file specified") || strings.Contains(lower, "0x00000002") || strings.Contains(lower, "0x1f") || strings.Contains(lower, "wintun")) {
		return true
	}
	return false
}

// isSWDWintunInstance reports whether instanceID is an ephemeral Wintun 0.14
// software-enumerated device node under SWD\WINTUN\.
func isSWDWintunInstance(instanceID string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(instanceID)), `SWD\WINTUN\`)
}

// isWintunDevice reports whether a Windows Network-class PnP device belongs
// to Wintun, matching either Hardware ID "Wintun" (covering SWD\WINTUN\* and
// ROOT\NET\* Wintun nodes) or the SWD\WINTUN\ device instance prefix.
func isWintunDevice(instanceID string, hardwareIDs []string) bool {
	if isSWDWintunInstance(instanceID) {
		return true
	}
	for _, hwid := range hardwareIDs {
		h := strings.TrimSpace(hwid)
		if strings.EqualFold(h, "Wintun") || strings.HasPrefix(strings.ToUpper(h), `WINTUN\`) {
			return true
		}
	}
	return false
}

// classifyWintunDevNode decides whether a Windows Network-class PnP devnode is
// a healthy running Wintun adapter (which must never be touched), a broken or
// orphaned Wintun node safe to remove, or an unrelated/non-removable device.
// Inputs: instanceID is the device instance ID; hardwareIDs are SPDRP_HARDWAREID
// values; cmResult/status/problem come from CM_Get_DevNode_Status.
// Returns: wintunNodeHealthyActive, wintunNodeBroken, or wintunNodeIgnore.
func classifyWintunDevNode(instanceID string, hardwareIDs []string, cmResult, status, problem uint32) wintunNodeClass {
	if !isWintunDevice(instanceID, hardwareIDs) {
		return wintunNodeIgnore
	}
	if cmResult == cmCRSuccess && (status&dnStarted) != 0 && (status&dnHasProblem) == 0 {
		return wintunNodeHealthyActive
	}
	if cmResult == cmCRSuccess && (status&dnStarted) == 0 && (status&dnHasProblem) != 0 {
		switch problem {
		case cmProbFailedAdd, cmProbFailedStart, cmProbFailedInstall, cmProbPhantom:
			return wintunNodeBroken
		case cmProbDisabled:
			if isSWDWintunInstance(instanceID) {
				return wintunNodeBroken
			}
		}
		return wintunNodeIgnore
	}
	if cmResult == cmCRNoSuchDevnode && isSWDWintunInstance(instanceID) {
		// Healthy closed Wintun 0.14 adapters destroy their SWD\Wintun\{GUID}
		// node on WintunCloseAdapter; a non-present SWD\Wintun node is a
		// phantom left behind by an abrupt process termination.
		return wintunNodeBroken
	}
	return wintunNodeIgnore
}

// resolveWindowsServiceImagePath turns a Windows kernel service ImagePath
// value (such as "\SystemRoot\System32\drivers\wintun.sys" or
// "System32\DriverStore\FileRepository\wintun.inf_amd64_...\wintun.sys") into
// a regular Win32 path rooted under systemRoot (e.g. "C:\Windows").
func resolveWindowsServiceImagePath(raw, systemRoot string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.TrimSpace(systemRoot) == "" {
		return ""
	}
	s = strings.Trim(s, `"`)
	root := strings.TrimRight(strings.TrimSpace(systemRoot), `\/`)
	upper := strings.ToUpper(s)
	switch {
	case strings.HasPrefix(upper, `\??\`):
		s = s[4:]
	case strings.HasPrefix(upper, `\SYSTEMROOT\`):
		s = root + `\` + s[len(`\SYSTEMROOT\`):]
	case strings.HasPrefix(upper, `%SYSTEMROOT%\`):
		s = root + `\` + s[len(`%SYSTEMROOT%\`):]
	case strings.HasPrefix(upper, `SYSTEM32\`):
		s = root + `\` + s
	case strings.HasPrefix(upper, `SYSNATIVE\`):
		s = root + `\System32\` + s[len(`SYSNATIVE\`):]
	}
	return strings.ReplaceAll(s, "/", `\`)
}

var pnputilOEMPattern = regexp.MustCompile(`(?i)^oem[0-9]+\.inf$`)

// parsePnputilWintunOEMs extracts strictly validated Windows DriverStore
// published names ("oemXX.inf") from `pnputil /enum-drivers` output whose
// driver block has Original Name == "wintun.inf" and Provider == "WireGuard LLC".
// Notes: matches values rather than localized field labels so it works across
// English, Chinese, Japanese, and all other Windows display languages.
func parsePnputilWintunOEMs(output string) []string {
	var found []string
	flushBlock := func(oem string, hasWintunINF, hasWireGuardProvider bool) {
		if oem != "" && hasWintunINF && hasWireGuardProvider {
			norm := strings.ToLower(oem)
			if !slices.Contains(found, norm) {
				found = append(found, norm)
			}
		}
	}

	var curOEM string
	var hasINF, hasProvider bool
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" {
			flushBlock(curOEM, hasINF, hasProvider)
			curOEM, hasINF, hasProvider = "", false, false
			continue
		}
		val, ok := splitPnputilValue(line)
		if !ok {
			continue
		}
		switch {
		case pnputilOEMPattern.MatchString(val):
			// Defensive guard in case a locale omits blank lines between blocks.
			if curOEM != "" {
				flushBlock(curOEM, hasINF, hasProvider)
				hasINF, hasProvider = false, false
			}
			curOEM = val
		case strings.EqualFold(val, "wintun.inf"):
			hasINF = true
		case strings.EqualFold(val, "WireGuard LLC"):
			hasProvider = true
		}
	}
	flushBlock(curOEM, hasINF, hasProvider)
	slices.Sort(found)
	return found
}

// splitPnputilValue extracts the trimmed value after ':' or full-width '：'.
func splitPnputilValue(line string) (string, bool) {
	idx := strings.IndexByte(line, ':')
	sepLen := 1
	if fi := strings.Index(line, "："); fi >= 0 && (idx < 0 || fi < idx) {
		idx = fi
		sepLen = len("：")
	}
	if idx < 0 {
		return "", false
	}
	val := strings.TrimSpace(line[idx+sepLen:])
	return val, val != ""
}
