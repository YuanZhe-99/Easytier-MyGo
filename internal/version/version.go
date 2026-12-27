// Package version holds the single product version shared by every binary.
package version

import (
	"strconv"
	"strings"
)

// Version is the product version. mygo.json must carry the same value
// (checked by TestManifestMatches); release tags are "v" + Version.
const Version = "0.10.1"

// Valid reports whether v is a valid semantic version ("0.6.3", "v0.6.3",
// "0.6.3-rc.1"). Empty or malformed strings return false.
func Valid(v string) bool {
	_, _, ok := parse(v)
	return ok
}

// Older reports whether version a is strictly older than b per SemVer 2.0.0
// precedence (a pre-release such as "0.6.4-rc.1" is older than "0.6.4").
// Notes: fails closed — if a is malformed and b is valid, Older returns true
// so downgrade/update checks refuse unparseable versions.
func Older(a, b string) bool {
	pa, preA, okA := parse(a)
	pb, preB, okB := parse(b)
	if !okA {
		return okB
	}
	if !okB {
		return false
	}
	return compare(pa, preA, pb, preB) < 0
}

// Newer reports whether version a is strictly newer than b per SemVer 2.0.0
// precedence. Malformed versions always return false.
func Newer(a, b string) bool {
	pa, preA, okA := parse(a)
	pb, preB, okB := parse(b)
	if !okA || !okB {
		return false
	}
	return compare(pa, preA, pb, preB) > 0
}

func parse(v string) (nums [3]int, pre string, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if s == "" {
		return nums, "", false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
		if pre == "" {
			return nums, "", false
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return nums, "", false
	}
	for i, p := range parts {
		if p == "" || len(p) > 9 {
			return nums, "", false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nums, "", false
		}
		nums[i] = n
	}
	return nums, pre, true
}

func compare(pa [3]int, preA string, pb [3]int, preB string) int {
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case preA == preB:
		return 0
	case preA == "":
		return 1
	case preB == "":
		return -1
	}
	sa, sb := strings.Split(preA, "."), strings.Split(preB, ".")
	for i := 0; i < len(sa) && i < len(sb); i++ {
		if sa[i] == sb[i] {
			continue
		}
		na, errA := strconv.Atoi(sa[i])
		nb, errB := strconv.Atoi(sb[i])
		switch {
		case errA == nil && errB == nil:
			if na < nb {
				return -1
			}
			return 1
		case errA == nil:
			return -1
		case errB == nil:
			return 1
		case sa[i] < sb[i]:
			return -1
		default:
			return 1
		}
	}
	if len(sa) < len(sb) {
		return -1
	}
	return 1
}
