// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"fmt"
	"os"
	"strings"

	"github.com/TaraTheStar/gabija/internal/catalog"
)

// ClientAddress is the name other devices use for this box.
func ClientAddress(c *catalog.Catalog) string {
	if c.Settings.Address != "" {
		return c.Settings.Address
	}
	host, _ := os.Hostname()
	return host
}

// RenderEnsoConfig is a complete ensō config for a laptop that uses this box
// as its model server. ensō runs on the laptop, so gabija cannot install it;
// what it can do is hand over a config with nothing left to fill in.
//
// Sampling settings are deliberately absent: they are part of each model's
// served command on the box, so they follow the model when "default" moves.
// The context size cannot follow that way, which is why the file says to
// generate it again.
func RenderEnsoConfig(c *catalog.Catalog, address, key string) string {
	set := c.Settings
	var b strings.Builder
	fmt.Fprintf(&b, "# ensō config for the model server on %s, written by 'gabija client enso'.\n", address)
	b.WriteString("# Save it as ~/.config/enso/config.toml on the machine you run ensō on.\n")
	b.WriteString("# Run the command again when the box's default model changes: the context\n")
	b.WriteString("# sizes below belong to that model.\n\n")
	b.WriteString("default_provider = \"box\"\n\n")
	b.WriteString("[providers.box]\n")
	fmt.Fprintf(&b, "endpoint = %q\n", "http://"+address+":"+set.Port()+"/v1")
	b.WriteString("model = \"default\"\n")
	if key != "" {
		fmt.Fprintf(&b, "api_key = %q\n", key)
	}
	if d := c.Serve(set.DefaultModel); d != nil && d.Context > 0 {
		fmt.Fprintf(&b, "context_window = %d\n", d.Context)
		// ensō takes the level in tokens.
		if d.CompactAt > 0 {
			fmt.Fprintf(&b, "compaction_budget = %d\n", d.Context/100*d.CompactAt)
		}
	}
	// The box serves one request at a time per model.
	b.WriteString("concurrency = 1\n")
	return b.String()
}

// ClientEnso returns the ensō config for this box, with the real key.
func (s *Stack) ClientEnso() (string, error) {
	set := s.Cat.Settings
	key := ""
	if set.Auth {
		var err error
		if key, err = s.Key(); err != nil {
			return "", err
		}
	}
	if strings.HasPrefix(set.Listen, "127.") || strings.HasPrefix(set.Listen, "localhost:") {
		s.UI.Warn("The model server listens on %s only, so another machine cannot reach it.", set.Listen)
	}
	return RenderEnsoConfig(s.Cat, ClientAddress(s.Cat), key), nil
}
