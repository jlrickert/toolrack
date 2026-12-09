package update

import (
	"strconv"
	"strings"
)

// version is a parsed release version: MAJOR.MINOR.PATCH with an optional
// -PRERELEASE suffix. Build metadata (+…) is ignored.
type version struct {
	nums [3]int
	pre  string
}

// parseVersion reads "1.2.3", "v1.2.3", or "1.2.3-rc.1". ok is false for
// anything else, such as the "dev" of a local build.
func parseVersion(s string) (v version, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && pre == "" {
		return version{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || (len(p) > 1 && p[0] == '0') {
			return version{}, false
		}
		v.nums[i] = n
	}
	v.pre = pre
	return v, true
}

// Released reports whether s is a release version this package can compare.
// A local build's "dev" is not.
func Released(s string) bool {
	_, ok := parseVersion(s)
	return ok
}

// Newer reports whether version a is newer than version b. It is false when
// either is not a release version.
func Newer(a, b string) bool {
	va, ok1 := parseVersion(a)
	vb, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range va.nums {
		if va.nums[i] != vb.nums[i] {
			return va.nums[i] > vb.nums[i]
		}
	}
	switch {
	case va.pre == vb.pre:
		return false
	case va.pre == "":
		// A release is newer than its own prereleases.
		return true
	case vb.pre == "":
		return false
	}
	return comparePrerelease(va.pre, vb.pre) > 0
}

// comparePrerelease orders two prerelease strings field by field: numeric
// fields by value, others as text, and a numeric field before a text one.
func comparePrerelease(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		}
		return strings.Compare(as[i], bs[i])
	}
	return len(as) - len(bs)
}
