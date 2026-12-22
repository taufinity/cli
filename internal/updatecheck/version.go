package updatecheck

import (
	"regexp"
	"strconv"
	"strings"
)

// describeRE is the tail `git describe` puts after a tag: "-3-gabcdef" (three
// commits past the tag), "-dirty", or both. Such a build holds everything the
// tag holds, so it must not be read as a pre-release of it.
var describeRE = regexp.MustCompile(`^(?:\d+-g[0-9a-f]+)?(?:-?dirty)?$`)

// semver is the numeric core of a release tag ("v1.2.3") plus whether it has a
// pre-release suffix. Build metadata is dropped.
type semver struct {
	major, minor, patch int
	pre                 string
}

// parseSemver reads "v1.2.3", "1.2.3", "v1.2.3-rc1", "v1.2.3+meta" or a git
// describe version ("v1.2.3-3-gabcdef", read as v1.2.3). Anything
// else (a short SHA, "dev", a pseudo-version with a date in brackets) is not a
// release and returns ok=false, so it can never be compared.
func parseSemver(v string) (semver, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	var s semver
	if i := strings.IndexByte(v, '-'); i >= 0 {
		if tail := v[i+1:]; !describeRE.MatchString(tail) {
			s.pre = tail
		}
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

// SameVersion reports whether a and b name the same release, with or without a
// leading v. Text that is no release version is compared as it is.
func SameVersion(a, b string) bool {
	va, oka := parseSemver(a)
	vb, okb := parseSemver(b)
	if oka && okb {
		return va == vb
	}
	return a == b
}

// IsRelease reports whether v can be compared to a release at all.
func IsRelease(v string) bool {
	_, ok := parseSemver(v)
	return ok
}

// HasDescribeTail reports whether v is a build made after its tag (git describe form, v0.6.32-3-gabcdef).
func HasDescribeTail(v string) bool {
	return describeTail.MatchString(v)
}

var describeTail = regexp.MustCompile(`-\d+-g[0-9a-f]{4,}(?:-?dirty)?$`)
