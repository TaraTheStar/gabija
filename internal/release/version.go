// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	versionRE = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.]+))?$`)
	// What 'git describe' appends to a build that is not exactly a tag.
	describeRE = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+)?(-dirty)?$`)
)

// IsRelease reports whether a version names a published release. A build
// from a working tree reads much like one made ready for release, and it
// cannot be told whether a release is newer than itself.
func IsRelease(version string) bool {
	return versionRE.MatchString(version) && describeRE.FindString(version) == ""
}

// Older reports whether release a comes before release b. It is false when
// either is not a release: nothing is known of how such a build stands to
// another, and every caller acts only on a version it knows to be older.
//
// The order is the one releases are numbered by: the three numbers first,
// and a version made ready for a release (v1.2.0-rc.1) before that release.
func Older(a, b string) bool {
	if !IsRelease(a) || !IsRelease(b) {
		return false
	}
	x, y := versionRE.FindStringSubmatch(a), versionRE.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		if c := compareNumbers(x[i], y[i]); c != 0 {
			return c < 0
		}
	}
	return comparePre(x[4], y[4]) < 0
}

// compareNumbers orders two runs of digits by value, however long they are.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// comparePre orders what follows the dash. A version without one is the
// release itself and comes last. Otherwise the parts between the dots are
// compared in turn: numbers by value and before words, words by spelling,
// and the shorter of two that agree so far comes first.
func comparePre(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		_, aErr := strconv.ParseUint(as[i], 10, 64)
		_, bErr := strconv.ParseUint(bs[i], 10, 64)
		var c int
		switch {
		case aErr == nil && bErr == nil:
			c = compareNumbers(as[i], bs[i])
		case aErr == nil:
			c = -1
		case bErr == nil:
			c = 1
		default:
			c = strings.Compare(as[i], bs[i])
		}
		if c != 0 {
			return c
		}
	}
	return len(as) - len(bs)
}
