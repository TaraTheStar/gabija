// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"strings"
	"testing"
)

const containersOn = fintanOn + "fintan_containers = true\nfintan_containers_image = \"registry.example/alpine:3@sha256:abc\"\n"

func TestContainersAreOffUnlessTheBoxTurnsThemOn(t *testing.T) {
	c, err := fintanCatalog(t, fintanOn)
	if err != nil {
		t.Fatal(err)
	}
	if c.RunsContainers() {
		t.Error("a box that says nothing must not run code")
	}
	if _, got := renderFintan(t, fintanOn); strings.Contains(got, "containers") {
		t.Errorf("fintan was told of containers nobody turned on:\n%s", got)
	}
}

func TestContainersAreNamedToFintan(t *testing.T) {
	c, err := fintanCatalog(t, containersOn+"[fintan.containers]\nmemory = \"4g\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if !c.RunsContainers() || len(c.Warnings) != 0 {
		t.Fatalf("runs = %v, warnings = %v", c.RunsContainers(), c.Warnings)
	}
	set, got := renderFintan(t, containersOn+"fintan_user = \"hearth\"\n[fintan.containers]\nmemory = \"4g\"\n")
	if want := "[containers]\nasked_by = 'hearth'\nimage = 'registry.example/alpine:3@sha256:abc'\nmemory = '4g'\nsocket = '/run/fintan-containers/ask'\n"; !strings.Contains(got, want) {
		t.Errorf("config =\n%s", got)
	}
	if got := ContainersImage(set); got != "registry.example/alpine:3@sha256:abc" {
		t.Errorf("image to pull = %q", got)
	}
	// An image of the box's own is the one fetched.
	set, _ = renderFintan(t, containersOn+"[fintan.containers]\nimage = \"registry.example/mine:1\"\n")
	if got := ContainersImage(set); got != "registry.example/mine:1" {
		t.Errorf("image to pull = %q", got)
	}
}

func TestContainersUnit(t *testing.T) {
	want := `[Unit]
Description=Containers for fintan (managed by gabija)

[Service]
ExecStart=/usr/local/bin/fintan containers -config /etc/fintan/fintan.toml -state /var/lib/fintan-containers/state
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`
	if got := ContainersUnitContent(); got != want {
		t.Errorf("unit =\n%s", got)
	}
	if got := ContainersTmpfilesContent("someone"); !strings.HasSuffix(got, "\nd /run/fintan-containers 0755 someone - -\n") {
		t.Errorf("tmpfiles =\n%s", got)
	}
}

func TestContainersWarnings(t *testing.T) {
	for name, tt := range map[string]struct{ settings, want string }{
		"a socket of the box's own": {containersOn + "[fintan.containers]\nsocket = \"/run/mine/ask\"\n", "socket of your own"},
		"settings and not on":       {fintanOn + "[fintan.containers]\nmemory = \"4g\"\n", "fintan_containers is not on"},
		"no fintan":                 {strings.TrimPrefix(containersOn, fintanOn), "nothing to run containers for"},
	} {
		c, err := fintanCatalog(t, tt.settings)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if c.RunsContainers() || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], tt.want) {
			t.Errorf("%s: runs = %v, warnings = %v", name, c.RunsContainers(), c.Warnings)
		}
	}
}

func TestContainersRefusals(t *testing.T) {
	for name, tt := range map[string]struct{ settings, want string }{
		"no image":          {fintanOn + "fintan_containers = true\n", "fintan_containers_image"},
		"fintan's account":  {containersOn + "fintan_containers_user = \"fintan\"\n", "an account of its own"},
		"the model server":  {containersOn + "fintan_containers_user = \"llama\"\n", "an account of its own"},
		"the search server": {containersOn + "fintan_containers_user = \"searxng\"\n", "an account of its own"},
		"root":              {containersOn + "fintan_containers_user = \"root\"\n", "an account of its own"},
		"a shell in name":   {fintanOn + "fintan_containers = true\nfintan_containers_image = \"img; rm -rf /\"\n", "plain image name"},
	} {
		if _, err := fintanCatalog(t, tt.settings); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestChannelCannotTurnContainersOn(t *testing.T) {
	channel, local := fixture(t)
	write(t, channel, map[string]string{"channel.toml": "default_model = \"alpha\"\nfintan_containers = true\nfintan_containers_image = \"registry.example/alpine:3\"\n"})
	if _, err := Load(Options{ChannelDir: channel, LocalDir: local}); err == nil || !strings.Contains(err.Error(), "cannot turn on fintan_containers") {
		t.Errorf("a channel turned containers on: %v", err)
	}
}
