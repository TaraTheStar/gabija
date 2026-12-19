// SPDX-License-Identifier: AGPL-3.0-or-later

package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelOlder(t *testing.T) {
	for _, tc := range []struct {
		release, min string
		older        bool
	}{
		{"6.18.0-1-amd64", "6.18", false},
		{"6.17.9+deb14-amd64", "6.18", true},
		{"7.3.4+deb14-amd64", "6.18", false},
		{"5.99.0", "6.18", true},
		{"6.2-rc1", "6.18", true},
	} {
		if got := kernelOlder(tc.release, tc.min); got != tc.older {
			t.Errorf("kernelOlder(%q, %q) = %v", tc.release, tc.min, got)
		}
	}
}

func TestMissingBootParams(t *testing.T) {
	want := []string{"iommu=pt", "amdgpu.gttsize=126976"}
	// A longer value that merely starts with a wanted one is not a match.
	got := missingBootParams("BOOT_IMAGE=/vmlinuz quiet iommu=pt amdgpu.gttsize=1269760\n", want)
	if strings.Join(got, " ") != "amdgpu.gttsize=126976" {
		t.Errorf("missing = %q", got)
	}
	if got := missingBootParams("quiet amdgpu.gttsize=126976 iommu=pt", want); len(got) != 0 {
		t.Errorf("missing = %q, want none", got)
	}
}

func TestGrubDropin(t *testing.T) {
	got := grubDropinContent([]string{"a=1", "b"})
	want := "# Written by gabija. Edit boot_params in gabija.toml, not this file.\n" +
		"GRUB_CMDLINE_LINUX_DEFAULT=\"$GRUB_CMDLINE_LINUX_DEFAULT a=1 b\"\n"
	if got != want {
		t.Errorf("drop-in =\n%s", got)
	}
}

func TestOldKernel(t *testing.T) {
	got := oldKernel("6.12.117+deb13-amd64", "6.18", "trixie")
	for _, want := range []string{"6.12.117+deb13-amd64", "6.18", "trixie-backports main", "apt install -t trixie-backports linux-image-amd64"} {
		if !strings.Contains(got, want) {
			t.Errorf("it does not say %q: %s", want, got)
		}
	}
}

// What the box boots by is grub's own file. The comment and the recovery
// entry are not it.
func TestGrubHas(t *testing.T) {
	want := []string{"iommu=pt", "a.b=1"}
	config := "# iommu=pt a.b=1\n\tlinux\t/vmlinuz root=UUID=x ro single \n"
	if grubHas(config, want) {
		t.Error("a comment was taken for an entry")
	}
	if !grubHas(config+"\tlinux\t/vmlinuz root=UUID=x ro quiet iommu=pt a.b=1\n", want) {
		t.Error("the entry with both was not seen")
	}
	if grubHas("\tlinux /vmlinuz iommu=pt\n\tlinux /vmlinuz a.b=1\n", want) {
		t.Error("two entries with half each were taken for one")
	}
}

func TestAnOlderGabijaDoesNotReplaceANewerOne(t *testing.T) {
	dir := t.TempDir()
	exe, self := filepath.Join(dir, "download", "gabija"), filepath.Join(dir, "bin", "gabija")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("running"), 0o755)
	installed := func(v string) func(string) string { return func(string) string { return v } }
	read := func() string {
		raw, _ := os.ReadFile(self)
		return string(raw)
	}

	// A box that has none yet gets this one.
	if wrote, err := installSelfAt(exe, self, "v1.0.0", installed("")); err != nil || !wrote || read() != "running" {
		t.Fatalf("first install: wrote=%v err=%v", wrote, err)
	}
	if wrote, err := installSelfAt(exe, self, "v1.0.0", installed("v1.0.0")); err != nil || wrote {
		t.Errorf("the same file again: wrote=%v err=%v", wrote, err)
	}
	if wrote, err := installSelfAt(self, self, "v1.0.0", installed("v1.0.0")); err != nil || wrote {
		t.Errorf("run from where it is installed: wrote=%v err=%v", wrote, err)
	}

	os.WriteFile(self, []byte("installed"), 0o755)
	_, err := installSelfAt(exe, self, "v1.0.0", installed("v1.1.0"))
	if err == nil || read() != "installed" {
		t.Fatalf("an older release replaced a newer one (err = %v)", err)
	}
	for _, want := range []string{"v1.0.0", "v1.1.0", exe, "gabija setup"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// Applying from the older copy is refused the same way, and from the
	// one in place it is not.
	if err := olderThanInstalled(exe, self, "v1.0.0", "apply", installed("v1.1.0")); err == nil || !strings.Contains(err.Error(), "gabija apply") {
		t.Errorf("an older copy was let apply: %v", err)
	}
	if err := olderThanInstalled(self, self, "v1.0.0", "apply", installed("v1.1.0")); err != nil {
		t.Errorf("the installed gabija was refused: %v", err)
	}
	if err := olderThanInstalled(exe, self, "v1.1.0", "apply", installed("v1.1.0")); err != nil {
		t.Errorf("a copy of the same release was refused: %v", err)
	}
	if _, err := installSelfAt(exe, self, "v1.1.0", installed("v1.1.0-rc.1")); err != nil || read() != "running" {
		t.Errorf("a release did not replace the one made ready for it: %v", err)
	}

	// A build somebody made is theirs to install, whatever is there.
	os.WriteFile(self, []byte("installed"), 0o755)
	if _, err := installSelfAt(exe, self, "v1.0.0-3-g3f2a9c1", installed("v1.1.0")); err != nil || read() != "running" {
		t.Errorf("a build from a working tree was not installed: %v", err)
	}
}

func TestInstalledApart(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "gabija")
	if installedApart("/home/user/gabija", self) {
		t.Error("a box with none installed")
	}
	os.WriteFile(self, nil, 0o755)
	if !installedApart("/home/user/gabija", self) || installedApart(self, self) {
		t.Error("a copy was not told from the one installed")
	}
}
