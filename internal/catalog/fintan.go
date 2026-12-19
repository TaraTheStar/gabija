// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Where fintan lives on a box. The binary, the configuration and the unit
// are root's, so the daemon cannot replace what it runs or what it is told;
// everything it stores is under its own account's home.
const (
	FintanBin        = "/usr/local/bin/fintan"
	FintanConfigFile = "/etc/fintan/fintan.toml"
	FintanUnitFile   = "/etc/systemd/system/fintan.service"
	FintanHome       = "/var/lib/fintan"
	// FintanKeyFile holds the model server's key. The configuration is
	// world-readable, so it names this file and never carries the key.
	FintanKeyFile = FintanHome + "/model.key"
	// FintanBackups is kept beside the data, not inside it, so a backup
	// never contains the earlier ones.
	FintanBackups = FintanHome + "/backups"

	fintanData = FintanHome + "/data"
	// What fintan itself does when its configuration has no [server]
	// section: it serves the machine it runs on and nothing else.
	fintanLocalOrigin = "http://localhost:8377"
)

// FintanSettings is fintan's whole configuration for this box: what gabija
// works out, with the box's own [fintan] table laid over it key by key.
func (c *Catalog) FintanSettings() (map[string]any, error) {
	set := c.Settings
	own := set.Fintan

	_, elsewhere := lookup(own, "model", "endpoint")

	// answering is the model behind "default", or the first where the box
	// has no such name.
	name, answering := "default", set.DefaultModel
	if answering == "" && len(c.Serves) > 0 {
		answering = c.Serves[0].Name
		name = answering
	}
	// A box may start fintan on another model than its default. When that
	// is one this box serves, everything below is said of it. A name this
	// box does not know is passed on as it is, and what it can do is the
	// box's to say.
	chosen, _ := lookup(own, "model", "model")
	unknown := false
	if pick, ok := chosen.(string); ok && pick != name {
		if c.Serve(pick) != nil && !elsewhere {
			name, answering = pick, pick
		} else {
			unknown = true
		}
	}
	model := map[string]any{"endpoint": set.LocalEndpoint(), "model": name}
	// The channel's declaration for the model, which is also what another
	// box following the same channel serves under that name.
	if d := c.Serve(answering); d != nil && d.Context > 0 {
		model["context_window"] = int64(d.Context)
		// The level was chosen for that window. A box that states another
		// states its own level, or has none.
		if _, resized := lookup(own, "model", "context_window"); d.CompactAt > 0 && !resized {
			model["compact_at"] = int64(d.CompactAt)
		}
	}
	// Only of a model the server was started with here: a box that names
	// one gabija does not know says itself whether that one can see.
	if d := c.Serve(answering); d != nil && d.Sees() && !unknown {
		model["images"] = true
	}
	// The key is this box's model server's. Pointed at another server,
	// fintan must not send it there; that server's key is the operator's
	// to name.
	if set.Auth && !elsewhere {
		model["api_key_file"] = FintanKeyFile
	}

	out := map[string]any{"data_dir": fintanData, "model": model}
	// The other models this box serves, for fintan's people to choose from.
	// Pointed at another server, fintan is told of none: what that server
	// has is not something this box knows.
	if !elsewhere {
		// "default" follows the channel's pick, so the page is given the
		// name of what it currently is.
		if name == "default" && answering != "" && !unknown {
			model["label"] = answering
		}
		var others []any
		for _, s := range c.Serves {
			// fintan takes a model once, and the one above is already
			// there. Beside a name this box does not know, every model it
			// serves is another.
			if s.Name == answering && !unknown {
				continue
			}
			m := map[string]any{"model": s.Name}
			if s.Context > 0 {
				m["context_window"] = int64(s.Context)
			}
			if s.CompactAt > 0 {
				m["compact_at"] = int64(s.CompactAt)
			}
			if s.Sees() {
				m["images"] = true
			}
			if s.Restricted != nil && *s.Restricted {
				m["restricted"] = true
			}
			others = append(others, m)
		}
		if len(others) > 0 {
			out["models"] = others
		}
	}
	// With a name of its own fintan serves that name and nothing else; its
	// own default for the port is the one browsers use.
	if r := set.Reach; r != nil {
		server := map[string]any{"origin": r.Origin(), "cert": FintanCertFile, "key": FintanCertKey}
		if r.Port != 0 {
			server["listen"] = ":" + strconv.Itoa(r.Port)
		}
		out["server"] = server
	}
	// The search service gabija runs listens on this box only, so nothing
	// stands between it and fintan and no certificate is needed.
	if c.RunsSearXNG() {
		out["search"] = map[string]any{"searxng": set.SearXNGEndpoint()}
	}
	// Who starts containers is told the same from the same file, so what a
	// box sets under [fintan.containers] reaches both.
	if c.RunsContainers() {
		out["containers"] = map[string]any{
			"socket": ContainersSocket, "asked_by": set.FintanUser, "image": set.FintanContainersImage,
		}
	}
	if err := overlay(out, own, "[fintan]"); err != nil {
		return nil, err
	}

	dir, ok := out["data_dir"].(string)
	if clean := filepath.Clean(dir); !ok || !filepath.IsAbs(clean) || strings.Count(clean, "/") < 2 {
		return nil, fmt.Errorf("[fintan] data_dir %v must be an absolute path below the root directory", out["data_dir"])
	} else {
		out["data_dir"] = clean
	}
	return out, nil
}

// overlay lays the box's table over gabija's. A table stays a table and a
// value stays a value: the other way round is a slip that fintan would only
// report after it had been stopped to take the new file.
func overlay(base, own map[string]any, label string) error {
	for k, v := range own {
		sub, isTable := v.(map[string]any)
		old, had := base[k]
		oldTable, wasTable := old.(map[string]any)
		switch {
		case had && isTable != wasTable:
			return fmt.Errorf("%s %s: fintan takes a %s here", label, k, map[bool]string{true: "table", false: "single value"}[wasTable])
		case isTable && wasTable:
			if err := overlay(oldTable, sub, label+" "+k); err != nil {
				return err
			}
		default:
			base[k] = v
		}
	}
	return nil
}

func lookup(m map[string]any, table, key string) (any, bool) {
	t, _ := m[table].(map[string]any)
	v, ok := t[key]
	return v, ok
}

// RenderFintan is the file gabija installs as fintan's configuration.
func RenderFintan(settings map[string]any) (string, error) {
	body, err := toml.Marshal(settings)
	if err != nil {
		return "", err
	}
	return GeneratedHeader + ". Do not edit: the next 'gabija apply' rewrites it.\n" +
		"# Settings of your own go under [fintan] in /etc/gabija/gabija.toml, in the\n" +
		"# names used here, and win over what gabija works out.\n\n" + string(body), nil
}

// FintanDataDir is where fintan keeps everything people say to it.
func FintanDataDir(settings map[string]any) string {
	dir, _ := settings["data_dir"].(string)
	return dir
}

// FintanUsesLocalKey reports whether fintan is to read the key gabija keeps
// for this box's own model server.
func FintanUsesLocalKey(settings map[string]any) bool {
	v, _ := lookup(settings, "model", "api_key_file")
	return v == FintanKeyFile
}

// FintanOrigin is the address people open.
func FintanOrigin(settings map[string]any) string {
	if v, ok := lookup(settings, "server", "origin"); ok {
		if s, ok := v.(string); ok && s != "" {
			return strings.TrimSuffix(s, "/")
		}
	}
	return fintanLocalOrigin
}

// FintanIsLocal reports whether fintan serves only the box it runs on.
func FintanIsLocal(settings map[string]any) bool {
	return strings.HasPrefix(FintanOrigin(settings), "http://")
}

// fintanPrivilegedPort reports whether fintan is told to listen below 1024,
// which an unprivileged account may not do without being granted it.
func fintanPrivilegedPort(settings map[string]any) bool {
	server, ok := settings["server"].(map[string]any)
	if !ok {
		return false
	}
	listen, _ := server["listen"].(string)
	if listen == "" {
		// fintan's own default once a [server] section is present.
		listen = ":443"
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n < 1024
}

// FintanUnit is the service definition. It is a system unit under fintan's
// own account: it starts no containers itself, so it needs no user session.
// The daemon faces people's browsers and fetches web pages on a model's
// say-so, so it is given the directory it stores in and nothing else to
// write to.
func FintanUnit(user string, settings map[string]any) string {
	var b strings.Builder
	b.WriteString(`[Unit]
Description=fintan (managed by gabija)
After=network-online.target
Wants=network-online.target

[Service]
`)
	fmt.Fprintf(&b, "User=%s\n", user)
	fmt.Fprintf(&b, "ExecStart=%s serve -config %s\n", FintanBin, FintanConfigFile)
	b.WriteString(`Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
`)
	fmt.Fprintf(&b, "ReadWritePaths=%s\n", FintanDataDir(settings))
	if fintanPrivilegedPort(settings) {
		b.WriteString("AmbientCapabilities=CAP_NET_BIND_SERVICE\n")
	}
	b.WriteString(`
[Install]
WantedBy=multi-user.target
`)
	return b.String()
}
