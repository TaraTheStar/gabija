// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaraTheStar/gabija/internal/sys"
)

// fintanStandIn is a fintan that refuses any configuration with "refuse" in it,
// as fintan does a setting it does not know, and says who it is otherwise.
func fintanStandIn(name string) []byte {
	return []byte(`#!/bin/sh
[ "$1" = check-config ] && [ "$2" = -config ] || { echo "fintan: usage" >&2; exit 2; }
if grep -q refuse "$3"; then echo "fintan: $3: unknown setting: refuse" >&2; exit 1; fi
echo ` + name + `
`)
}

func TestCheckFintanConfig(t *testing.T) {
	binDir, confDir := t.TempDir(), t.TempDir()
	bin := filepath.Join(binDir, "fintan")
	if err := os.WriteFile(bin, fintanStandIn("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	var asked string
	run := func(name string, args ...string) (string, error) {
		out, err := sys.Output(name, args...)
		asked = out
		return out, err
	}
	empty := func(dir string) {
		t.Helper()
		left, _ := os.ReadDir(dir)
		for _, e := range left {
			if e.Name() != "fintan" {
				t.Errorf("left %s behind in %s", e.Name(), dir)
			}
		}
	}

	if err := checkFintanConfig(run, bin, nil, confDir, "[model]\n"); err != nil {
		t.Fatalf("the installed fintan accepting was refused: %v", err)
	}
	if asked != "installed" {
		t.Errorf("asked %q, not the installed fintan", asked)
	}

	err := checkFintanConfig(run, bin, nil, confDir, "refuse = 1\n")
	if err == nil || !strings.Contains(err.Error(), "unknown setting: refuse") {
		t.Fatalf("got %v, want fintan's own reason", err)
	}

	// A fintan about to be installed is the one asked, not the one in place.
	asked = ""
	if err := checkFintanConfig(run, bin, fintanStandIn("next"), confDir, "[model]\n"); err != nil {
		t.Fatal(err)
	}
	if asked != "next" {
		t.Errorf("asked %q, not the fintan about to be installed", asked)
	}
	if err := checkFintanConfig(run, bin, fintanStandIn("next"), confDir, "refuse = 1\n"); err == nil {
		t.Error("a configuration the next fintan refuses was accepted")
	}
	if got, _ := os.ReadFile(bin); string(got) != string(fintanStandIn("installed")) {
		t.Error("the installed fintan was changed")
	}
	empty(binDir)
	empty(confDir)
}
