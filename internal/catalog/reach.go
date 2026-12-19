// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Reach is how people get to fintan from outside the box: a name the
// household owns, a certificate for it, and the name kept pointed at the
// home connection. The port is the household's to forward in its router.
type Reach struct {
	// Name is the full name people will type, such as box.example.org.
	Name string `toml:"name"`
	// DNS is the company the domain's records are kept at.
	DNS string `toml:"dns"`
	// Domain is the domain the household owns, which the name is or is
	// under. The company's API is asked by domain, and a name does not say
	// where its domain begins: box.example.co.uk and box.home.example.org
	// are both four parts long. Left out, the domain is the name itself
	// when that has two parts, and all but the first of three.
	Domain string `toml:"domain"`
	// Email is given to the certificate authority, which writes to it when
	// something is wrong with the certificate. It may be left out.
	Email string `toml:"email"`
	// Port is the port people's browsers use, outside and in, and so part
	// of the address they type. Left out, gabija picks a high one for the
	// box the first time and keeps it. The sign-in page faces the internet,
	// and the port every scanner tries first is the wrong place for it.
	Port int `toml:"port"`
}

// Where the reach pieces live. Everything here is root's: these hold the
// keys that can set records in the household's domain. The two programs
// that use the keys run in containers, from images the channel pins, so
// the box takes them as their own projects publish them and not as a
// distribution happens to have built them.
const (
	reachState = StateDir + "/reach"
	// LegoDir is lego's own store: its account at the authority and every
	// certificate it has obtained.
	LegoDir = reachState + "/lego"
	// ReachCertOut is where a new certificate is handed out of lego's
	// container.
	ReachCertOut = reachState + "/cert"
	// DdclientConf holds the DNS host's keys in the form ddclient reads.
	DdclientConf  = reachState + "/ddclient.conf"
	DdclientCache = reachState + "/ddclient-cache"

	reachLib           = "/usr/local/lib/gabija"
	ReachCertScript    = reachLib + "/reach-cert"
	ReachHookScript    = reachLib + "/reach-hook"
	ReachAddressScript = reachLib + "/reach-address"

	// FintanTLSDir is where fintan reads its certificate. It is root's
	// directory, readable by fintan's group: the daemon serves the key and
	// cannot replace it.
	FintanTLSDir   = "/etc/fintan/tls"
	FintanCertFile = FintanTLSDir + "/fullchain.pem"
	FintanCertKey  = FintanTLSDir + "/privkey.pem"

	ReachCertUnit    = "gabija-reach-cert"
	ReachAddressUnit = "gabija-reach-address"
	systemUnitsDir   = "/etc/systemd/system"
)

// container is the start of every 'podman run' the reach scripts make. The
// programs only call out, so they get the host's network and nothing else
// of the host's: no capabilities, and only the directories named.
const container = "podman run --rm --pull never --network host --cap-drop all --security-opt no-new-privileges"

// dnsHost is what gabija knows about a company that keeps DNS records: the
// name lego has for it, the keys lego wants in its environment, and how
// ddclient is told the same keys.
type dnsHost struct {
	lego     string
	keys     []string
	ddclient func(env map[string]string) []string
	// clearProof is a shell command, run inside the ddclient image for its
	// curl with the keys in its environment, that deletes the proof
	// records. A run that was cut off leaves its record behind, and the
	// authority may hand the next run the same proof to present, which the
	// company then refuses as a duplicate.
	clearProof func(r *Reach) string
}

var dnsHosts = map[string]dnsHost{
	"porkbun": {
		lego: "porkbun",
		keys: []string{"PORKBUN_API_KEY", "PORKBUN_SECRET_API_KEY"},
		ddclient: func(env map[string]string) []string {
			return []string{
				"protocol=porkbun",
				"apikey=" + env["PORKBUN_API_KEY"],
				"secretapikey=" + env["PORKBUN_SECRET_API_KEY"],
			}
		},
		clearProof: func(r *Reach) string {
			sub, domain := r.Split()
			proof := "_acme-challenge"
			if sub != "" {
				proof += "." + sub
			}
			// The keys go in on curl's standard input: a program's
			// arguments can be read by anyone on the box.
			return `printf '{"apikey":"%s","secretapikey":"%s"}' "$PORKBUN_API_KEY" "$PORKBUN_SECRET_API_KEY" | ` +
				`curl -s -m 30 -o /dev/null -H 'Content-Type: application/json' -d @- ` +
				"https://api.porkbun.com/api/json/v3/dns/deleteByNameType/" + domain + "/TXT/" + proof
		},
	},
}

func knownDNSHosts() string {
	var names []string
	for n := range dnsHosts {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

var hostLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func (r *Reach) validate() error {
	// The name goes into shell scripts, unit files and ddclient's
	// configuration as written, so it is held to what a host name can be.
	labels := strings.Split(r.Name, ".")
	if len(labels) < 2 || len(r.Name) > 253 {
		return fmt.Errorf("[reach] name %q must be a full name such as box.example.org", r.Name)
	}
	for _, l := range labels {
		if !hostLabelRE.MatchString(l) || len(l) > 63 {
			return fmt.Errorf("[reach] name %q must be a full name in lower case, such as box.example.org", r.Name)
		}
	}
	if r.Domain != "" {
		for _, l := range strings.Split(r.Domain, ".") {
			if !hostLabelRE.MatchString(l) || len(l) > 63 {
				return fmt.Errorf("[reach] domain %q must be a domain in lower case, such as example.org", r.Domain)
			}
		}
		if !strings.Contains(r.Domain, ".") {
			return fmt.Errorf("[reach] domain %q must be a domain in lower case, such as example.org", r.Domain)
		}
		if r.Name != r.Domain && !strings.HasSuffix(r.Name, "."+r.Domain) {
			return fmt.Errorf("[reach] name %q is not %q or a name under it", r.Name, r.Domain)
		}
	} else if len(labels) > 3 {
		// Guessed wrong, the certificate would still be issued and the
		// name would never point home, with nothing to say why.
		return fmt.Errorf(`[reach] name %q has more than one part in front of its domain, or a domain with a two-part ending, and gabija cannot tell which. Say which domain you own, under [reach]:
        domain = %q
    or, for a domain with a two-part ending:
        domain = %q`, r.Name, strings.Join(labels[len(labels)-2:], "."), strings.Join(labels[len(labels)-3:], "."))
	}
	if _, ok := dnsHosts[r.DNS]; !ok {
		return fmt.Errorf("[reach] dns %q is not one gabija knows (%s)", r.DNS, knownDNSHosts())
	}
	if r.Port < 0 || r.Port > 65535 {
		return fmt.Errorf("[reach] port %d is not a port", r.Port)
	}
	if r.Email != "" {
		a, err := mail.ParseAddress(r.Email)
		if err != nil || a.Address != r.Email || strings.ContainsAny(r.Email, " '\"\\$`") {
			return fmt.Errorf("[reach] email %q is not a plain address", r.Email)
		}
	}
	return nil
}

// Origin is the address people open. A browser leaves its own port out, and
// fintan compares the address with what the browser sends.
func (r *Reach) Origin() string {
	if r.Port == 0 || r.Port == 443 {
		return "https://" + r.Name
	}
	return "https://" + r.Name + ":" + strconv.Itoa(r.Port)
}

// ReachPortFile holds the port gabija picked for a box whose [reach] names
// none, so that it is picked once.
func (c *Catalog) ReachPortFile() string { return filepath.Join(c.LocalDir, "reach.port") }

// loadReachPort takes the port picked earlier, when the settings give none.
func (c *Catalog) loadReachPort() {
	r := c.Settings.Reach
	if r == nil || r.Port != 0 {
		return
	}
	raw, err := os.ReadFile(c.ReachPortFile())
	if err != nil {
		return
	}
	if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n > 0 && n <= 65535 {
		r.Port = n
	}
}

// domain is the domain the name belongs to: the one the box names, or else
// the name itself when it has two parts and all but its first part
// otherwise. That guess is also where ddclient cuts a name it is told
// nothing more about.
func (r *Reach) domain() string {
	if r.Domain != "" {
		return r.Domain
	}
	if strings.Count(r.Name, ".") == 1 {
		return r.Name
	}
	_, domain, _ := strings.Cut(r.Name, ".")
	return domain
}

// atRoot reports whether the name is the domain itself and not a name under
// it.
func (r *Reach) atRoot() bool { return r.Name == r.domain() }

// Split gives the name as the DNS company's API wants it: the domain, and
// what stands in front of it ("" for the domain itself).
func (r *Reach) Split() (sub, domain string) {
	domain = r.domain()
	return strings.TrimSuffix(strings.TrimSuffix(r.Name, domain), "."), domain
}

// ReachEnvFile holds the DNS host's keys, in the names lego reads them by.
// It sits beside the box's settings and is root's alone; the settings file
// is world-readable.
func (c *Catalog) ReachEnvFile() string { return filepath.Join(c.LocalDir, "reach.env") }

// ParseEnv reads NAME=value lines as podman's --env-file does: the value is
// everything after the first '=', quotes included.
func ParseEnv(content string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// ReachKeyNames are the lines the DNS host's keys go under in the env file.
func (r *Reach) ReachKeyNames() []string { return dnsHosts[r.DNS].keys }

var envValueRE = regexp.MustCompile(`^[A-Za-z0-9_.+/=:-]+$`)

// CheckKeys reports what is missing from the env file, or a value that
// could not be a key.
func (r *Reach) CheckKeys(env map[string]string) error {
	for _, k := range r.ReachKeyNames() {
		v := env[k]
		if v == "" {
			return fmt.Errorf("%s is not set", k)
		}
		// The values are written into ddclient's configuration, where a
		// comma or a space would end them early.
		if !envValueRE.MatchString(v) {
			return fmt.Errorf("%s holds something other than a key (write it bare, without quotes)", k)
		}
	}
	return nil
}

// ReachCert is the script that obtains the certificate and, run again,
// renews it once it is due. The timer and 'gabija apply' both run this one
// file, so what renews unattended is what was seen to work.
//
// lego runs in a container and cannot reach fintan's directory, so its
// hook hands a new certificate out to a directory of gabija's and the
// script puts it in place from there. fintan notices the files change and
// serves the new one without a restart. The key goes first, so that a
// reader in between finds a pair that does not match and keeps the old one.
func (c *Catalog) ReachCert(group string) string {
	r := c.Settings.Reach
	args := []string{
		container,
		"--env-file", c.ReachEnvFile(),
		"-v", LegoDir + ":/data",
		"-v", ReachCertOut + ":/out",
		"-v", ReachHookScript + ":/hook:ro",
		c.Settings.LegoImage,
		"run", "--accept-tos",
		"--path", "/data",
		"--account-id", "box",
		"--dns", dnsHosts[r.DNS].lego,
		// lego waits until it can see the proof record before telling the
		// authority to look. The authority asks the domain's own name
		// servers, so those are the ones worth waiting on. The household's
		// resolver was asked for the record before it existed and goes on
		// answering that it does not, for as long as it remembers.
		"--dns.propagation.disable-rns",
		"--domains", r.Name,
		"--deploy-hook", "/hook",
	}
	if r.Email != "" {
		args = append(args, "--email", r.Email)
	}
	install := "install -o root -g " + group
	return "#!/bin/sh\n" + GeneratedHeader + ".\n" +
		"set -eu\n" +
		"umask 077\n" +
		"# Clear a proof record left by a run that was cut off.\n" +
		container + " --env-file " + c.ReachEnvFile() + " --entrypoint sh " + c.Settings.DdclientImage +
		" -c \"$(cat <<'CLEAR'\n" + dnsHosts[r.DNS].clearProof(r) + "\nCLEAR\n)\" || true\n" +
		strings.Join(args, " ") + " \"$@\"\n" +
		"new=" + ReachCertOut + "\n" +
		"if [ -s $new/fullchain.pem ] && [ -s $new/privkey.pem ] && ! cmp -s $new/fullchain.pem " + FintanCertFile + "; then\n" +
		"    " + install + " -d -m 0750 " + FintanTLSDir + "\n" +
		"    " + install + " -m 0640 $new/privkey.pem " + FintanCertKey + ".new\n" +
		"    " + install + " -m 0644 $new/fullchain.pem " + FintanCertFile + ".new\n" +
		"    mv -f " + FintanCertKey + ".new " + FintanCertKey + "\n" +
		"    mv -f " + FintanCertFile + ".new " + FintanCertFile + "\n" +
		"fi\n"
}

// ReachHook is what lego runs, inside its container, once it holds a new
// certificate.
func ReachHook() string {
	return "#!/bin/sh\n" + GeneratedHeader + ".\n" +
		"set -eu\n" +
		"umask 077\n" +
		"cp \"$LEGO_HOOK_CERT_KEY_PATH\" /out/privkey.pem\n" +
		"cp \"$LEGO_HOOK_CERT_PATH\" /out/fullchain.pem\n"
}

// ReachAddress is the script that sets the name's address record when the
// home connection's address has changed. ddclient is run once each time
// and not left running: a timer is one less thing to keep alive. With no
// daemon setting it runs once; told so outright (--daemon=0) this ddclient
// exits having done nothing.
func (c *Catalog) ReachAddress() string {
	return "#!/bin/sh\n" + GeneratedHeader + ".\n" +
		"exec " + container + " --entrypoint ddclient" +
		" -v " + DdclientConf + ":/conf/ddclient.conf:ro" +
		" -v " + DdclientCache + ":/cache " +
		c.Settings.DdclientImage +
		" --file /conf/ddclient.conf --cache /cache/ddclient.cache \"$@\"\n"
}

// Ddclient is the configuration that keeps the name pointed at the home
// connection's address, as the internet sees it. service is the address of
// a page that answers with the address a request came from.
func (c *Catalog) Ddclient(env map[string]string, service string) string {
	r := c.Settings.Reach
	lines := []string{
		GeneratedHeader + ". Do not edit: the next 'gabija apply' rewrites it.",
		"ssl=yes",
		"usev4=webv4",
		"webv4=" + service,
	}
	lines = append(lines, dnsHosts[r.DNS].ddclient(env)...)
	// ddclient takes the first part for a name under the domain unless it
	// is told where the domain begins.
	if _, domain := r.Split(); r.atRoot() || r.Domain != "" {
		lines = append(lines, "root-domain="+domain+" "+r.Name)
	} else {
		lines = append(lines, r.Name)
	}
	return strings.Join(lines, "\n") + "\n"
}

// ReachUnits are the timers that keep the certificate current and the name
// pointed home, by unit file path.
func ReachUnits() map[string]string {
	out := map[string]string{}
	add := func(name, what, script, when string) {
		out[filepath.Join(systemUnitsDir, name+".service")] = "[Unit]\nDescription=" + what + " (managed by gabija)\n" +
			"After=network-online.target\nWants=network-online.target\n\n" +
			"[Service]\nType=oneshot\nExecStart=" + script + "\n"
		out[filepath.Join(systemUnitsDir, name+".timer")] = "[Unit]\nDescription=" + what + " (managed by gabija)\n\n" +
			"[Timer]\n" + when + "\n\n[Install]\nWantedBy=timers.target\n"
	}
	// lego waits a random while of its own before renewing, so every box
	// does not ask the authority in the same minute.
	add(ReachCertUnit, "Renew fintan's certificate when it is due", ReachCertScript, "OnCalendar=daily\nRandomizedDelaySec=6h\nPersistent=true")
	add(ReachAddressUnit, "Keep fintan's name pointed at this connection", ReachAddressScript, "OnBootSec=2min\nOnUnitActiveSec=5min")
	return out
}
