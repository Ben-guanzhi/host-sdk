package extension

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrBadVersion is returned for a malformed semver or host window.
var ErrBadVersion = errors.New("extension: malformed version or window")

// version is a parsed semantic version (pre-release supported, build metadata ignored).
type version struct {
	major, minor, patch int64
	pre                 string
}

func parseVersion(s string) (version, error) {
	var v version
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		v.pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, ErrBadVersion
	}
	var err error
	if v.major, err = strconv.ParseInt(parts[0], 10, 64); err != nil {
		return v, ErrBadVersion
	}
	if v.minor, err = strconv.ParseInt(parts[1], 10, 64); err != nil {
		return v, ErrBadVersion
	}
	if v.patch, err = strconv.ParseInt(parts[2], 10, 64); err != nil {
		return v, ErrBadVersion
	}
	return v, nil
}

func (v version) compare(o version) int {
	for _, p := range [][2]int64{{v.major, o.major}, {v.minor, o.minor}, {v.patch, o.patch}} {
		if p[0] < p[1] {
			return -1
		}
		if p[0] > p[1] {
			return 1
		}
	}
	// A release sorts after any of its pre-releases.
	switch {
	case v.pre == o.pre:
		return 0
	case v.pre == "":
		return 1
	case o.pre == "":
		return -1
	}
	a, b := strings.Split(v.pre, "."), strings.Split(o.pre, ".")
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := comparePrePart(a[i], b[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

// comparePrePart orders one pre-release identifier pair by semver rules:
// numeric identifiers compare numerically and sort below alphanumeric ones.
func comparePrePart(a, b string) int {
	na, errA := strconv.ParseInt(a, 10, 64)
	nb, errB := strconv.ParseInt(b, 10, 64)
	switch {
	case errA == nil && errB == nil:
		switch {
		case na < nb:
			return -1
		case na > nb:
			return 1
		}
		return 0
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// SatisfiesHost reports whether hostVersion satisfies every comparator of a
// host window such as ">=3.2.0 <5.0.0". Supported comparators: >=, <=, >, <,
// =, ^ and ~. A malformed window returns ErrBadVersion rather than matching.
func SatisfiesHost(hostVersion, window string) (bool, error) {
	hv, err := parseVersion(hostVersion)
	if err != nil {
		return false, fmt.Errorf("%w: host version %q", err, hostVersion)
	}
	for _, term := range strings.Fields(window) {
		ok, err := satisfies(hv, term)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return len(strings.Fields(window)) > 0, nil
}

func satisfies(hv version, term string) (bool, error) {
	op := ""
	for _, cand := range []string{">=", "<=", ">", "<", "=", "^", "~"} {
		if strings.HasPrefix(term, cand) {
			op = cand
			break
		}
	}
	if op == "" {
		return false, fmt.Errorf("%w: comparator missing in %q", ErrBadVersion, term)
	}
	bv, err := parseVersion(strings.TrimPrefix(term, op))
	if err != nil {
		return false, fmt.Errorf("%w: %q", err, term)
	}
	c := hv.compare(bv)
	switch op {
	case ">=":
		return c >= 0, nil
	case "<=":
		return c <= 0, nil
	case ">":
		return c > 0, nil
	case "<":
		return c < 0, nil
	case "=":
		return c == 0, nil
	case "~":
		return c >= 0 && hv.major == bv.major && hv.minor == bv.minor, nil
	default: // "^": compatible with the leftmost non-zero component
		switch {
		case bv.major > 0:
			return c >= 0 && hv.major == bv.major, nil
		case bv.minor > 0:
			return c >= 0 && hv.major == 0 && hv.minor == bv.minor, nil
		default:
			return c >= 0 && hv.major == 0 && hv.minor == 0 && hv.patch == bv.patch, nil
		}
	}
}
