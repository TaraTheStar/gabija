// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import "testing"

func TestIsRelease(t *testing.T) {
	for v, want := range map[string]bool{
		"v1.2.3":                  true,
		"v1.2.3-rc1":              true,
		"dev":                     false,
		"":                        false,
		"3f2a9c1":                 false,
		"v1.2.3-dirty":            false,
		"v1.2.3-4-g3f2a9c1":       false,
		"v1.2.3-4-g3f2a9c1-dirty": false,
	} {
		if got := IsRelease(v); got != want {
			t.Errorf("IsRelease(%q) = %v", v, got)
		}
	}
}

func TestOlder(t *testing.T) {
	// Each is older than every one after it.
	order := []string{
		"v0.9.12", "v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-alpha.beta", "v1.0.0-beta",
		"v1.0.0-beta.2", "v1.0.0-beta.11", "v1.0.0-rc.1", "v1.0.0", "v1.0.1", "v1.2.0", "v1.10.0", "v2.0.0",
	}
	for i, a := range order {
		for j, b := range order {
			if got := Older(a, b); got != (i < j) {
				t.Errorf("Older(%q, %q) = %v", a, b, got)
			}
		}
	}
	// Nothing is said of a build that is not a release.
	for _, pair := range [][2]string{
		{"dev", "v1.0.0"}, {"v1.0.0", "dev"}, {"v1.0.0-3-g3f2a9c1", "v1.0.0"},
		{"v0.1.0", "v1.0.0-dirty"}, {"file-0a1b2c3d4e5f", "v1.0.0"}, {"", "v1.0.0"},
	} {
		if Older(pair[0], pair[1]) {
			t.Errorf("Older(%q, %q), of a build that is not a release", pair[0], pair[1])
		}
	}
}
