// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"strings"
	"testing"
	"time"

	"github.com/TaraTheStar/gabija/internal/catalog"
)

func TestSubtract(t *testing.T) {
	got := subtract([]string{"b", "", "a", "with space", "c"}, []string{"a", "c"})
	if strings.Join(got, "|") != "b|with space" {
		t.Errorf("unused = %q", got)
	}
}

func TestStaleImages(t *testing.T) {
	lines := []string{
		"sha256:aaa registry.example/img:vulkan 5 GB",
		"sha256:bbb registry.example/img:old 4 GB",
		"sha256:bbb registry.example/img:old 4 GB",
		"ccc <none>:<none> 1 GB",
		"",
	}
	got := staleImages(lines, []string{"aaa"})
	want := "ccc <none>:<none> 1 GB|sha256:bbb registry.example/img:old 4 GB"
	if strings.Join(got, "|") != want {
		t.Errorf("stale = %q", got)
	}
	if got := staleImages(lines, []string{"sha256:aaa", "bbb", "ccc"}); len(got) != 0 {
		t.Errorf("stale = %q, want none", got)
	}
}

func TestUnit(t *testing.T) {
	c := &catalog.Catalog{Settings: catalog.Defaults()}
	c.Settings.ModelsDir = "/srv/x/models"
	c.Paths = catalog.Paths{LlamaSwapBin: "/usr/local/bin/llama-swap", ConfigFile: "/home/llama/.config/llama-swap/config.yaml"}
	want := `[Unit]
Description=llama-swap model router (managed by gabija)

[Service]
ExecStart=/usr/local/bin/llama-swap --config /home/llama/.config/llama-swap/config.yaml --listen 0.0.0.0:8080
Restart=on-failure
RestartSec=3
Environment=PATH=/usr/local/bin:/usr/bin:/bin

[Install]
WantedBy=default.target
`
	if got := unitContent(c); got != want {
		t.Errorf("unit =\n%s", got)
	}
}

func testCatalog() *catalog.Catalog {
	ctx := 131072
	ttl := 600
	c := &catalog.Catalog{Settings: catalog.Defaults()}
	c.Settings.DefaultModel = "alpha"
	c.Serves = []*catalog.Serve{{Name: "alpha", Engine: "vulkan", TTL: &ttl, Context: ctx, CompactAt: 40}}
	return c
}

func TestEnsoConfig(t *testing.T) {
	c := testCatalog()
	want := `# ensō config for the model server on box.example, written by 'gabija client enso'.
# Save it as ~/.config/enso/config.toml on the machine you run ensō on.
# Run the command again when the box's default model changes: the context
# sizes below belong to that model.

default_provider = "box"

[providers.box]
endpoint = "http://box.example:8080/v1"
model = "default"
api_key = "sk-test"
context_window = 131072
compaction_budget = 52400
concurrency = 1
`
	if got := RenderEnsoConfig(c, "box.example", "sk-test"); got != want {
		t.Errorf("config =\n%s", got)
	}
	if got := RenderEnsoConfig(c, "box.example", ""); strings.Contains(got, "api_key") {
		t.Errorf("no key must mean no api_key line:\n%s", got)
	}
	c.Settings.Address = "10.0.0.5"
	if got := ClientAddress(c); got != "10.0.0.5" {
		t.Errorf("the address setting must win over the host name: %q", got)
	}
}

func TestFintanBackups(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := backupName(at, "file-abc"); got != "20300102T030405Z-file-abc.tar.gz" {
		t.Errorf("name = %s", got)
	}
	names := []string{"20300104T000000Z-c.tar.gz", "notes.txt", "20300101T000000Z-a.tar.gz", "", "20300103T000000Z-b.tar.gz", "20300105T000000Z-d.tar.gz"}
	if got := strings.Join(staleBackups(names, 3), ","); got != "20300101T000000Z-a.tar.gz" {
		t.Errorf("stale = %s", got)
	}
	// What was set aside to begin again is kept, and counts for nothing; a
	// copy cut off part way goes whatever else there is.
	odd := append([]string{"20290101T000000Z-start-over.tar.gz", "20300106T000000Z-e.tar.gz.part"}, names...)
	if got := strings.Join(staleBackups(odd, 3), ","); got != "20300106T000000Z-e.tar.gz.part,20300101T000000Z-a.tar.gz" {
		t.Errorf("stale = %s", got)
	}
	if got := staleBackups(names[:3], 3); got != nil {
		t.Errorf("stale = %q, want none", got)
	}
}

func TestFintanLink(t *testing.T) {
	out := `
  Nobody has joined this box yet. Open this link in a browser to become its
  first person and its operator. It works once and for 24 hours.

    http://localhost:8377/#/join/token

  Lost it? Run "fintan setup-link" for a new one.
`
	if got := linkIn(out); got != "http://localhost:8377/#/join/token" {
		t.Errorf("link = %q", got)
	}
	if got := linkIn("nothing here"); got != "" {
		t.Errorf("link = %q", got)
	}
	if fileVersion([]byte("a")) == fileVersion([]byte("b")) {
		t.Error("two binaries share a version")
	}
}
