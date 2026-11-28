package updatecheck

import (
	"strconv"
	"strings"
)

// semver is the numeric core of a release tag ("v1.2.3") plus whether it has a
// pre-release suffix. Build metadata is dropped.
type semver struct {
	major, minor, patch int
	pre                 string
}

// parseSemver reads "v1.2.3", "1.2.3", "v1.2.3-rc1" or "v1.2.3+meta". Anything
// else (a short SHA, "dev", a pseudo-version with a date in brackets) is not a
// release and returns ok=false, so it can never be compared.
func parseSemver(v string) (semver, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	var s semver
	if i := strings.IndexByte(v, '-'); i >= 0 {
		s.pre = v[i+1:]
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	nums := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semver{}, false
		}
		nums[i] = n
	}
	s.major, s.minor, s.patch = nums[0], nums[1], nums[2]
	return s, true
}

// IsNewerVersion reports whether latest is a semantically newer release than
// current. Either side that is not a release version gives false.
func IsNewerVersion(current, latest string) bool {
	c, ok := parseSemver(current)
	if !ok {
		return false
	}
	l, ok := parseSemver(latest)
	if !ok {
		return false
	}
	switch {
	case l.major != c.major:
		return l.major > c.major
	case l.minor != c.minor:
		return l.minor > c.minor
	case l.patch != c.patch:
		return l.patch > c.patch
	}
	// Same numbers: a release is newer than its own pre-release.
	return c.pre != "" && l.pre == ""
}
