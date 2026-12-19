// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"fmt"
	"strconv"
	"strings"
)

// Where the search service lives on a box. Everything is in its account's
// home, so removing the service is removing the account.
const (
	SearXNGHome = "/var/lib/searxng"
	// SearXNGConfigDir is what the container sees as /etc/searxng.
	SearXNGConfigDir    = SearXNGHome + "/config"
	SearXNGSettingsFile = SearXNGConfigDir + "/settings.yml"
	// SearXNGSecretFile holds the key SearXNG signs with. It is made once:
	// a new one at every apply would be a change at every apply.
	SearXNGSecretFile = SearXNGHome + "/secret"
	SearXNGUnit       = "searxng.service"
	SearXNGUnitFile   = SearXNGHome + "/.config/systemd/user/" + SearXNGUnit
	// SearXNGContainer is the container's name, which is how it is stopped.
	SearXNGContainer = "gabija-searxng"
)

// RunsSearXNG reports whether this box is to run the search service: it is
// turned on, fintan is there to use it, and the box has not pointed fintan
// at a search service of its own.
func (c *Catalog) RunsSearXNG() bool {
	set := c.Settings
	if !set.SearXNG || !set.RunsFintan() {
		return false
	}
	_, own := lookup(set.Fintan, "search", "searxng")
	return !own
}

// SearXNGEndpoint is the search service as fintan reaches it.
func (s *Settings) SearXNGEndpoint() string {
	return "http://127.0.0.1:" + strconv.Itoa(s.SearXNGPort)
}

// SearXNGSettings is the file SearXNG reads. It starts from SearXNG's own
// defaults and changes what a service for one program on one box needs:
// answers as JSON, which is the form fintan asks for, and no rate limiter,
// whose job is to keep strangers from overusing a public instance and which
// would need a second service beside this one.
func SearXNGSettings(secret string) string {
	return GeneratedHeader + ". Do not edit: the next 'gabija apply' rewrites it.\n" +
		fmt.Sprintf(`use_default_settings: true
server:
  secret_key: %q
  limiter: false
  public_instance: false
  image_proxy: false
search:
  formats:
    - html
    - json
`, secret)
}

// SearXNGUnitContent is the service definition. It is a user unit for the
// reason llama-swap's is: the container is rootless and lives in its
// account's session. The container is given nothing to write to but
// memory, no capabilities, and its settings read-only; it is published on
// this box's own address, so only programs on the box reach it.
func SearXNGUnitContent(s *Settings) string {
	run := []string{
		"/usr/bin/podman run --rm --replace --name " + SearXNGContainer,
		"--pull never --cap-drop all --security-opt no-new-privileges",
		"--read-only --tmpfs /tmp --tmpfs /var/cache/searxng",
		"--publish 127.0.0.1:" + strconv.Itoa(s.SearXNGPort) + ":8080",
		"--volume " + SearXNGConfigDir + ":/etc/searxng:ro",
		s.SearXNGImage,
	}
	return fmt.Sprintf(`[Unit]
Description=SearXNG web search for fintan (managed by gabija)

[Service]
ExecStart=%s
ExecStop=/usr/bin/podman stop -t 10 %s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, strings.Join(run, " "), SearXNGContainer)
}
