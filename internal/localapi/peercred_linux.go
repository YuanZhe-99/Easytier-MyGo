//go:build linux

package localapi

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// socketCredentials is Linux's SO_PEERCRED plus the peer's supplementary
// groups from /proc/<pid>/status, verified against the kernel-reported UID/GID
// so PID reuse cannot attribute another process's supplementary groups.
func socketCredentials(fd int) (Peer, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return Peer{}, err
	}
	p := Peer{UID: cred.Uid, GID: cred.Gid, PID: uint32(cred.Pid), Elevated: cred.Uid == 0, Known: true}
	if cred.Pid > 0 {
		p.Groups = procGroups(int(cred.Pid), cred.Uid, cred.Gid)
	}
	return p, nil
}

// procGroups reads the "Groups:" line of /proc/<pid>/status only when its
// "Uid:" and "Gid:" lines match wantUID and wantGID (real and effective).
func procGroups(pid int, wantUID, wantGID uint32) []uint32 {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return nil
	}
	return parseProcStatusGroups(string(data), wantUID, wantGID)
}

// parseProcStatusGroups parses /proc/<pid>/status and returns supplementary
// groups only if real and effective UID/GID match the SO_PEERCRED identity.
func parseProcStatusGroups(status string, wantUID, wantGID uint32) []uint32 {
	var uidOK, gidOK bool
	var groups []uint32
	for _, line := range strings.Split(status, "\n") {
		if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
			fields := strings.Fields(rest)
			if len(fields) >= 2 {
				rUID, err1 := strconv.ParseUint(fields[0], 10, 32)
				eUID, err2 := strconv.ParseUint(fields[1], 10, 32)
				uidOK = err1 == nil && err2 == nil && uint32(rUID) == wantUID && uint32(eUID) == wantUID
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "Gid:"); ok {
			fields := strings.Fields(rest)
			if len(fields) >= 2 {
				rGID, err1 := strconv.ParseUint(fields[0], 10, 32)
				eGID, err2 := strconv.ParseUint(fields[1], 10, 32)
				gidOK = err1 == nil && err2 == nil && uint32(rGID) == wantGID && uint32(eGID) == wantGID
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "Groups:"); ok {
			for _, f := range strings.Fields(rest) {
				if v, err := strconv.ParseUint(f, 10, 32); err == nil {
					groups = append(groups, uint32(v))
				}
			}
		}
	}
	if !uidOK || !gidOK {
		return nil
	}
	return groups
}
