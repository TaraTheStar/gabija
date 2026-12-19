// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/TaraTheStar/gabija/internal/catalog"
)

// What has to be restarted is remembered by the next run, and once it has
// been restarted it is not.
func TestAnOwedRestartOutlivesTheRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	owed := func(name string) owed {
		return (&Stack{Cat: &catalog.Catalog{Paths: catalog.Paths{StateDir: dir}}}).owedBy(name)
	}
	if owed("a").is() || owed("a").done() != nil {
		t.Fatal("a restart nobody asked for")
	}
	if err := owed("a").mark(); err != nil {
		t.Fatal(err)
	}
	if !owed("a").is() || owed("b").is() {
		t.Fatal("the next run does not know of it, or takes it for another's")
	}
	if err := owed("a").done(); err != nil || owed("a").is() {
		t.Fatalf("still owed: %v", err)
	}
}

func TestAServiceThatKeepsCrashingIsNotUp(t *testing.T) {
	for name, tc := range map[string]struct {
		look func(second int) (string, bool)
		up   bool
	}{
		"steady":                    {func(int) (string, bool) { return "7", true }, true},
		"slow to answer":            {func(s int) (string, bool) { return "7", s > 12 }, true},
		"crashed once, then steady": {func(s int) (string, bool) { return strconv.Itoa(1 + min(s/3, 1)), true }, true},
		"a new process every 3 s":   {func(s int) (string, bool) { return strconv.Itoa(1 + s/3), true }, false},
		"gone between tries":        {func(s int) (string, bool) { return "7", s%4 != 3 }, false},
		"never started":             {func(int) (string, bool) { return "0", true }, false},
		"systemd does not say":      {func(int) (string, bool) { return "", true }, false},
		"never answers":             {func(int) (string, bool) { return "7", false }, false},
	} {
		second := 0
		if got := staysUp(func() (string, bool) { return tc.look(second) }, func() { second++ }); got != tc.up {
			t.Errorf("%s: up = %v", name, got)
		}
	}
}

func TestLastSize(t *testing.T) {
	for out, want := range map[string]int{"Avail\n 1234G": 1234, "53G\t/models/x": 53, "": 0, "du: cannot access": 0} {
		if got := lastSize(out); got != want {
			t.Errorf("lastSize(%q) = %d, want %d", out, got, want)
		}
	}
}

func TestEmptyDrive(t *testing.T) {
	dir := t.TempDir()
	read := func() []os.DirEntry {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	if !emptyDrive(read()) {
		t.Error("an empty directory")
	}
	os.Mkdir(filepath.Join(dir, "lost+found"), 0o700)
	if !emptyDrive(read()) {
		t.Error("a new filesystem")
	}
	os.Mkdir(filepath.Join(dir, "photos"), 0o700)
	if emptyDrive(read()) {
		t.Error("somebody's drive was taken for an empty one")
	}
}
