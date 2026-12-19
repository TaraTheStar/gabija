// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"fmt"
	"net"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
)

// Settings are layered: built-in defaults, then the channel's picks, then the
// box's own gabija.toml. Later layers win, key by key.
type Settings struct {
	// Channel names a directory to use in place of the built-in channel.
	// Only a box's own file may set it.
	Channel string `toml:"channel"`

	ServiceUser      string   `toml:"service_user"`
	ModelsDir        string   `toml:"models_dir"`
	Listen           string   `toml:"listen"`
	Auth             bool     `toml:"auth"`
	DefaultTTL       int      `toml:"default_ttl"`
	HealthTimeout    int      `toml:"health_timeout"`
	UMATargetGiB     int      `toml:"uma_target_gib"`
	BootParams       []string `toml:"boot_params"`
	KernelMin        string   `toml:"kernel_min"`
	Models           []string `toml:"models"`
	ExtraModels      []string `toml:"extra_models"`
	DefaultModel     string   `toml:"default_model"`
	LlamaSwapVersion string   `toml:"llama_swap_version"`

	// LlamaSwapSHA256 is the hash llama_swap_version was pinned to, or ""
	// for none; once loaded, LlamaSwapVersion holds the tag alone (see
	// splitPin).
	LlamaSwapSHA256 string `toml:"-"`

	// RequestCaptures keeps the latest requests and replies, whole, in
	// llama-swap's memory for its Activity page, where anyone who can open
	// the page reads them. Only a box's own file may turn it on: reading
	// what people said is each household's to choose.
	RequestCaptures bool `toml:"request_captures"`

	// Address is how other devices reach this box: a host name or an IP.
	// It is the one place client-facing output takes the box's name from.
	Address string `toml:"address"`

	// InstallFintan turns fintan on for this box. Only a box's own file may
	// set it.
	InstallFintan bool `toml:"install_fintan"`
	// FintanVersion is the release of fintan to install, which the channel
	// sets, pinned as a release is; after loading it holds the tag alone.
	FintanVersion string `toml:"fintan_version"`
	// FintanSHA256 is the hash it was pinned to, or "" for none.
	FintanSHA256 string `toml:"-"`
	// FintanBinary names a fintan binary on disk to run in place of the
	// release, for trying a build. Naming one turns fintan on by itself.
	FintanBinary string `toml:"fintan_binary"`
	// FintanUser is the account fintan runs under, one of its own.
	FintanUser string `toml:"fintan_user"`
	// Fintan is the operator's own part of fintan's configuration, in
	// fintan's setting names. It is laid over what gabija works out, and
	// fintan, not gabija, is what knows which names exist.
	Fintan map[string]any `toml:"fintan"`

	// FintanContainers lets fintan run code, in containers started under an
	// account apart from its own. Only a box's own file may set it: which
	// people may have code run on their machine is each household's to
	// choose.
	FintanContainers bool `toml:"fintan_containers"`
	// FintanContainersUser is the account they run under, one of its own.
	FintanContainersUser string `toml:"fintan_containers_user"`
	// FintanContainersImage is what they are made from, which the channel
	// sets.
	FintanContainersImage string `toml:"fintan_containers_image"`

	// Reach gives fintan a name of the household's own. Only a box's own
	// file may set it.
	Reach *Reach `toml:"reach"`
	// LegoImage and DdclientImage are the container images of the two
	// programs reach runs: lego obtains the certificate and ddclient keeps
	// the name's address record.
	LegoImage     string `toml:"lego_image"`
	DdclientImage string `toml:"ddclient_image"`

	// SearXNG turns on a search service of the box's own, which fintan's
	// personas then search the web through. Only a box's own file may set
	// it: it sends what people search for out to search engines, and that
	// is each household's to choose.
	SearXNG bool `toml:"searxng"`
	// SearXNGUser is the account it runs under, one of its own.
	SearXNGUser string `toml:"searxng_user"`
	// SearXNGPort is where it listens, on this box only.
	SearXNGPort int `toml:"searxng_port"`
	// SearXNGImage is its container image, which the channel sets.
	SearXNGImage string `toml:"searxng_image"`
}

// Defaults are what a box gets when neither the channel nor its own file
// says anything.
func Defaults() Settings {
	return Settings{
		ServiceUser:          "llama",
		Listen:               "0.0.0.0:8080",
		Auth:                 true,
		DefaultTTL:           600,
		HealthTimeout:        300,
		UMATargetGiB:         96,
		BootParams:           []string{"iommu=pt", "amdgpu.gttsize=126976", "ttm.pages_limit=32505856"},
		KernelMin:            "6.18",
		LlamaSwapVersion:     "latest",
		FintanUser:           "fintan",
		FintanContainersUser: "fintan-containers",
		SearXNGUser:          "searxng",
		SearXNGPort:          8378,
	}
}

var bootParamRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._,:=/@+-]*$`)

// A release is named exactly. fintan may change how its data is stored when
// a new one first starts, so a box moves to one when its channel does and not
// on whichever day it happens to ask.
var fintanVersionRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

var userNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

// A release is pinned as an image is: its tag, then "@sha256:" and the hash
// of its archive for this platform. The hash is then what the download is
// checked against, and not the checksums the release publishes beside it,
// which change with the release. Tag and hash are one value so that a box
// naming a tag of its own names it without the channel's hash.
var pinRE = regexp.MustCompile(`^([^@\s/]+)(?:@sha256:([0-9a-f]{64}))?$`)

func splitPin(key, value string) (tag, sum string, err error) {
	if value == "" {
		return "", "", nil
	}
	m := pinRE.FindStringSubmatch(value)
	if m == nil {
		return "", "", fmt.Errorf("%s %q must be a release tag, optionally followed by @sha256: and the archive's hash in 64 lowercase hex digits", key, value)
	}
	if m[1] == "latest" && m[2] != "" {
		return "", "", fmt.Errorf("%s: \"latest\" changes with each release, so it cannot be pinned to one archive", key)
	}
	return m[1], m[2], nil
}

// isPinned reports whether a release a channel names is pinned, as a channel's
// must be: one left to the release's own checksums is a box following
// whatever the release is changed to.
func isPinned(value string) bool {
	return value == "" || value == "latest" || strings.Contains(value, "@sha256:")
}

func (s *Settings) validate() error {
	var err error
	if s.LlamaSwapVersion, s.LlamaSwapSHA256, err = splitPin("llama_swap_version", s.LlamaSwapVersion); err != nil {
		return err
	}
	if s.FintanVersion, s.FintanSHA256, err = splitPin("fintan_version", s.FintanVersion); err != nil {
		return err
	}
	if !userNameRE.MatchString(s.ServiceUser) {
		return fmt.Errorf("service_user %q is not a valid user name", s.ServiceUser)
	}
	// The models directory is what prune deletes from, so it must be a real
	// path of its own and never the root or something directly beneath it.
	if s.ModelsDir != "" {
		clean := filepath.Clean(s.ModelsDir)
		if !filepath.IsAbs(clean) || strings.Count(clean, "/") < 2 {
			return fmt.Errorf("models_dir %q must be an absolute path below the root directory", s.ModelsDir)
		}
		s.ModelsDir = clean
	}
	if s.DefaultTTL < 0 || s.HealthTimeout < 0 {
		return fmt.Errorf("default_ttl and health_timeout must not be negative")
	}
	// Grub's scripts run the file these are written to, as root.
	for _, p := range s.BootParams {
		if !bootParamRE.MatchString(p) {
			return fmt.Errorf("boot_params %q is not a plain kernel argument", p)
		}
	}
	if _, port, err := net.SplitHostPort(s.Listen); err != nil || port == "" {
		return fmt.Errorf("listen %q must be ADDRESS:PORT", s.Listen)
	}
	if strings.ContainsAny(s.Address, " \t/") {
		return fmt.Errorf("address %q must be a bare host name or IP", s.Address)
	}
	if !userNameRE.MatchString(s.FintanUser) {
		return fmt.Errorf("fintan_user %q is not a valid user name", s.FintanUser)
	}
	// Each account holds what the other must not reach: the model server
	// its key, fintan everything its people have said.
	if s.FintanUser == s.ServiceUser || s.FintanUser == "root" {
		return fmt.Errorf("fintan_user must be an account of fintan's own, not %q", s.FintanUser)
	}
	if s.FintanBinary != "" && !filepath.IsAbs(s.FintanBinary) {
		return fmt.Errorf("fintan_binary %q must be an absolute path", s.FintanBinary)
	}
	if s.FintanVersion != "" && !fintanVersionRE.MatchString(s.FintanVersion) {
		return fmt.Errorf("fintan_version %q must be a release tag, like v1.2.3", s.FintanVersion)
	}
	if s.InstallFintan && s.FintanBinary == "" && s.FintanVersion == "" {
		return fmt.Errorf("install_fintan needs fintan_version, which the channel sets, or a build of your own named in fintan_binary")
	}
	if !userNameRE.MatchString(s.SearXNGUser) {
		return fmt.Errorf("searxng_user %q is not a valid user name", s.SearXNGUser)
	}
	// It reads whatever search engines send back, so it is kept from what
	// the other two accounts hold.
	if s.SearXNGUser == s.ServiceUser || s.SearXNGUser == s.FintanUser || s.SearXNGUser == "root" {
		return fmt.Errorf("searxng_user must be an account of the search service's own, not %q", s.SearXNGUser)
	}
	if s.SearXNGPort < 1024 || s.SearXNGPort > 65535 {
		return fmt.Errorf("searxng_port %d must be between 1024 and 65535", s.SearXNGPort)
	}
	if s.SearXNG {
		if s.SearXNGImage == "" {
			return fmt.Errorf("searxng needs searxng_image, which the channel sets")
		}
		if strings.ContainsAny(s.SearXNGImage, " \t'\"\\$`;&|%") {
			return fmt.Errorf("searxng_image must be a plain image name")
		}
	}
	if !userNameRE.MatchString(s.FintanContainersUser) {
		return fmt.Errorf("fintan_containers_user %q is not a valid user name", s.FintanContainersUser)
	}
	// It runs code a model wrote, and whoever holds podman can read all its
	// account can, so the account is nobody else's.
	switch s.FintanContainersUser {
	case s.ServiceUser, s.FintanUser, s.SearXNGUser, "root":
		return fmt.Errorf("fintan_containers_user must be an account of its own, not %q", s.FintanContainersUser)
	}
	if s.FintanContainers {
		if s.FintanContainersImage == "" {
			return fmt.Errorf("fintan_containers needs fintan_containers_image, which the channel sets")
		}
		if strings.ContainsAny(s.FintanContainersImage, " \t'\"\\$`;&|%") {
			return fmt.Errorf("fintan_containers_image must be a plain image name")
		}
	}
	if s.Reach != nil {
		if err := s.Reach.validate(); err != nil {
			return err
		}
		if s.LegoImage == "" || s.DdclientImage == "" {
			return fmt.Errorf("[reach] needs lego_image and ddclient_image, which the channel sets")
		}
		if strings.ContainsAny(s.LegoImage+s.DdclientImage, " \t'\"\\$`;&|") {
			return fmt.Errorf("lego_image and ddclient_image must be plain image names")
		}
	}
	return nil
}

// RunsFintan reports whether this box is to run fintan.
func (s *Settings) RunsFintan() bool { return s.InstallFintan || s.FintanBinary != "" }

// Port is the port part of the listen address.
func (s *Settings) Port() string {
	return s.Listen[strings.LastIndex(s.Listen, ":")+1:]
}

// LocalAddress is where the model server is found from the box itself: the
// address it listens on, or the box's own when it listens on all of them.
func (s *Settings) LocalAddress() string {
	host, port, _ := net.SplitHostPort(s.Listen)
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// LocalEndpoint is the model server's API as seen from the box itself.
func (s *Settings) LocalEndpoint() string { return "http://" + s.LocalAddress() + "/v1" }

// Paths are where the stack lives on a box. Everything the service needs is
// in the service user's home, so removing the stack is removing that user.
type Paths struct {
	ServiceHome  string
	ModelsDir    string
	ConfigDir    string
	ConfigFile   string
	KeyFile      string
	UnitFile     string
	LlamaSwapBin string
	StateDir     string
}

// The fixed locations outside the service user's home.
const (
	LlamaSwapBin = "/usr/local/bin/llama-swap"
	StateDir     = "/var/lib/gabija"
)

func (s *Settings) paths() Paths {
	// Before setup has created the user there is no home to look up; the
	// conventional one keeps 'render' meaningful on any machine.
	home := "/home/" + s.ServiceUser
	if u, err := user.Lookup(s.ServiceUser); err == nil && u.HomeDir != "" {
		home = u.HomeDir
	}
	models := s.ModelsDir
	if models == "" {
		models = filepath.Join(home, "models")
	}
	cfg := filepath.Join(home, ".config", "llama-swap")
	return Paths{
		ServiceHome:  home,
		ModelsDir:    models,
		ConfigDir:    cfg,
		ConfigFile:   filepath.Join(cfg, "config.yaml"),
		KeyFile:      filepath.Join(cfg, "backend-key"),
		UnitFile:     filepath.Join(home, ".config", "systemd", "user", "llama-swap.service"),
		LlamaSwapBin: LlamaSwapBin,
		StateDir:     StateDir,
	}
}

// RefreshPaths works the paths out again, for when setup has just created
// the service user and its home is now known.
func (c *Catalog) RefreshPaths() { c.Paths = c.Settings.paths() }
