// SPDX-License-Identifier: AGPL-3.0-or-later

// Package stack is day-to-day convergence: the llama-swap binary, engine
// images, model files, the generated config, and the service. Each step
// compares what is declared with what is there and acts only on a
// difference.
package stack

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/release"
	"github.com/TaraTheStar/gabija/internal/sys"
	"github.com/TaraTheStar/gabija/internal/ui"
)

const (
	llamaSwapRepo = "mostlygeek/llama-swap"
	llamaSwap     = "llama-swap"
	unit          = "llama-swap.service"
)

type Stack struct {
	UI      *ui.UI
	Cat     *catalog.Catalog
	Release *release.Client

	// Pull re-pulls engine images even when present, to pick up a new build
	// behind a rolling tag. Refetch re-runs every model download.
	Pull    bool
	Refetch bool
	// AskFirst has large downloads agreed to before they begin.
	AskFirst bool
	// StartOver lets fintan be moved to a new address when it has people,
	// by setting its data aside and beginning again.
	StartOver bool

	acct *sys.Account
	// outside is this connection's address as the internet sees it, once
	// reach has learned it.
	outside string
	// startOver is what guardMove settled: fintan's data is to be set aside
	// and begun again.
	startOver bool
}

func (s *Stack) account() (*sys.Account, error) {
	if s.acct != nil {
		return s.acct, nil
	}
	a, err := sys.LookupAccount(s.Cat.Settings.ServiceUser)
	if errors.Is(err, sys.ErrNoAccount) {
		return nil, fmt.Errorf("service user '%s' does not exist yet. Run 'gabija setup' first", s.Cat.Settings.ServiceUser)
	}
	if err != nil {
		return nil, err
	}
	s.acct = a
	return a, nil
}

// Apply makes the box match what is declared.
func (s *Stack) Apply() error {
	if _, err := s.account(); err != nil {
		return err
	}
	for _, step := range []func() error{
		s.guardMove,
		s.ensureLlamaSwap,
		s.ensureImages,
		s.ensureModels,
		s.ensureKey,
		s.installConfig,
		s.installUnit,
		s.ensureService,
		s.applyReach,
		s.applySearXNG,
		s.applyFintan,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	s.summary()
	s.reachSummary()
	s.fintanSummary()
	return nil
}

// needGitHub says plainly that there is no way out to where releases are,
// before something fails for it in other words.
func needGitHub() error {
	for _, h := range []string{"github.com", "api.github.com"} {
		if err := sys.NeedHost(h); err != nil {
			return err
		}
	}
	return nil
}

// fetchRelease downloads one program out of a release, checked against the
// hash it is pinned to or else the release's checksums, and the tag it came
// from.
func fetchRelease(rc *release.Client, repo, version, pinned, program string) (binary []byte, tag string, err error) {
	rel, err := rc.Get(repo, version)
	if err != nil {
		return nil, "", err
	}
	tarball, err := rc.Download(rel, pinned)
	if err != nil {
		return nil, "", err
	}
	files, err := release.Extract(tarball, program)
	if err != nil {
		return nil, "", err
	}
	return files[program], rel.Tag, nil
}

// ---------------------------------------------------------------- llama-swap

func (s *Stack) stampPath() string { return filepath.Join(s.Cat.Paths.StateDir, "llama-swap.version") }

// installedLlamaSwap is the version recorded at install time. It is recorded
// instead of parsed out of '--version', whose format is not ours to rely on.
func (s *Stack) installedLlamaSwap() string {
	raw, _ := os.ReadFile(s.stampPath())
	return strings.TrimSpace(string(raw))
}

func (s *Stack) ensureLlamaSwap() error {
	u, want, bin := s.UI, s.Cat.Settings.LlamaSwapVersion, s.Cat.Paths.LlamaSwapBin
	u.Say("llama-swap")

	have := s.installedLlamaSwap()
	if st, err := os.Stat(bin); err == nil && st.Mode()&0o111 != 0 {
		if want == "latest" {
			if have == "" {
				have = "version not recorded"
			}
			u.OK("Installed (%s); not pinned, so left alone", have)
			return nil
		}
		if want == have {
			u.OK("Installed: %s", have)
			return nil
		}
	}

	if err := needGitHub(); err != nil {
		return err
	}
	binary, tag, err := fetchRelease(s.Release, llamaSwapRepo, want, s.Cat.Settings.LlamaSwapSHA256, "llama-swap")
	if err != nil {
		return err
	}
	if err := sys.ReplaceFile(bin, binary, 0o755); err != nil {
		return err
	}
	if err := sys.ReplaceFile(s.stampPath(), []byte(tag+"\n"), 0o644); err != nil {
		return err
	}
	if have != "" {
		u.OK("Installed %s (was %s)", tag, have)
	} else {
		u.OK("Installed %s", tag)
	}
	return s.owedBy(llamaSwap).mark()
}

// -------------------------------------------------------------------- images

func (s *Stack) imageID(image string) string {
	id, _ := s.acct.Output("podman", "image", "inspect", "--format", "{{.Id}}", image)
	return strings.TrimPrefix(id, "sha256:")
}

func (s *Stack) ensureImages() error {
	u := s.UI
	u.Say("Engines")

	for _, eng := range s.Cat.ActiveEngines() {
		img := s.Cat.Engines[eng].Image
		before := s.imageID(img)
		if before != "" && !s.Pull {
			u.OK("%s: %s", eng, img)
			continue
		}
		u.Warn("%s: pulling %s (several GB)", eng, img)
		if err := s.acct.Run("podman", "pull", img); err != nil {
			return err
		}
		after := s.imageID(img)
		if before != after {
			if err := s.owedBy(llamaSwap).mark(); err != nil {
				return err
			}
			u.OK("%s: now %.12s", eng, after)
		} else {
			u.OK("%s: already current", eng)
		}
	}
	return nil
}

// -------------------------------------------------------------------- models

// ensureHF installs the Hugging Face CLI. pipx is how Debian wants Python
// tools installed for a user; it lands in the service user's ~/.local/bin,
// which the account's PATH already has.
func (s *Stack) ensureHF() error {
	hf := filepath.Join(s.acct.Home, ".local", "bin", "hf")
	if s.acct.Exists(hf) {
		return nil
	}
	s.UI.Warn("Installing the Hugging Face CLI for %s", s.acct.Name)
	// Forced, because an install that was cut off leaves its directory
	// behind, and pipx then takes it for done.
	if err := s.acct.Run("pipx", "install", "--force", "huggingface_hub[cli]"); err != nil {
		return err
	}
	// Without hf_xet the client quietly falls back to a much slower
	// transfer.
	if !s.acct.Succeeds("pipx", "inject", "huggingface_hub", "hf_xet") {
		s.UI.Warn("Could not add hf_xet; downloads will work but be slower.")
	}
	if !s.acct.Exists(hf) {
		return fmt.Errorf("hf not found after install. Check 'pipx list' as %s", s.acct.Name)
	}
	return nil
}

// ensureModelsDir makes the models directory the service account's. Under
// its home the account makes it for itself; on a drive of its own the place
// is root's, and a new drive's top directory is too.
//
// Root hands over only a directory that nobody but root could have put
// there. The account runs a server that faces the network, and anything it
// can change on the way to the directory it could point at a directory of
// the system's instead.
func (s *Stack) ensureModelsDir() error {
	dir, acct := s.Cat.Paths.ModelsDir, s.acct
	writable := func() bool { return acct.Succeeds("test", "-d", dir, "-a", "-w", dir, "-a", "-x", dir) }
	if acct.Succeeds("mkdir", "-p", "--", dir) && writable() {
		return nil
	}
	byHand := fmt.Sprintf("Give it to that account (sudo chown -h %s: %s), and check that every directory above it can be entered", acct.Name, dir)
	f, err := sys.OpenApart(dir)
	var shared *sys.NotApartError
	switch {
	case errors.As(err, &shared) && shared.Link:
		return fmt.Errorf("the models directory %s cannot be used: %s is a link to somewhere else, and gabija does not follow one to hand a directory over. Set models_dir in /etc/gabija/gabija.toml to the directory itself", dir, shared.Path)
	case errors.As(err, &shared):
		return fmt.Errorf("'%s' cannot write to the models directory %s, and gabija does not hand it over itself, because %s can be changed by somebody other than root. %s", acct.Name, dir, shared.Path, byHand)
	case err != nil:
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	if emptyDrive(entries) {
		// Through what was opened, and not by name again.
		if err := f.Chown(int(acct.UID), int(acct.GID)); err != nil {
			return err
		}
		if writable() {
			s.UI.OK("%s now belongs to '%s'", dir, acct.Name)
			return nil
		}
	}
	return fmt.Errorf("'%s' cannot write to the models directory %s. %s", acct.Name, dir, byHand)
}

// emptyDrive reports whether a directory holds nothing of anybody's. A
// freshly made filesystem holds one directory, for what a repair finds.
func emptyDrive(entries []os.DirEntry) bool {
	for _, e := range entries {
		if e.Name() != lostFound {
			return false
		}
	}
	return true
}

const lostFound = "lost+found"

// announceDownloads says how much is about to be fetched, before any of it.
func (s *Stack) announceDownloads() error {
	u, dir := s.UI, s.Cat.Paths.ModelsDir
	var wanted, have int
	var names []string
	for _, f := range s.Cat.Fetches {
		target := filepath.Join(dir, f.Dir)
		if s.acct.Exists(filepath.Join(target, f.Marker())) {
			continue
		}
		name := f.Dir
		if f.GB > 0 {
			name = fmt.Sprintf("%s (about %d GB)", f.Dir, f.GB)
			wanted += f.GB
			have += s.gigabytes("du", "-s", "-BG", "--", target)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil
	}
	free := s.gigabytes("df", "-BG", "--output=avail", dir)
	u.Warn("To download: %s", strings.Join(names, ", "))
	u.Line("   %d GB is free in %s", free, dir)
	if wanted-have > free {
		u.Warn("That is more than there is room for. To choose fewer, set models in /etc/gabija/gabija.toml.")
	}
	if s.AskFirst {
		return u.Confirm("Download now?")
	}
	return nil
}

// gigabytes reads the size a command answers with on its last line, 0 when
// it does not.
func (s *Stack) gigabytes(name string, args ...string) int {
	out, _ := s.acct.Output(name, args...)
	return lastSize(out)
}

func lastSize(out string) int {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSuffix(f[0], "G"))
	return n
}

func (s *Stack) ensureModels() error {
	u, modelsDir := s.UI, s.Cat.Paths.ModelsDir
	u.Say("Models")

	if err := s.ensureModelsDir(); err != nil {
		return err
	}
	if err := s.announceDownloads(); err != nil {
		return err
	}
	ready := false
	for _, f := range s.Cat.Fetches {
		target := filepath.Join(modelsDir, f.Dir)
		marker := filepath.Join(target, f.Marker())
		if !s.Refetch && s.acct.Exists(marker) {
			u.OK("%s: downloaded", f.Dir)
			continue
		}

		if !ready {
			if err := s.ensureHF(); err != nil {
				return err
			}
			for _, h := range []string{"huggingface.co", "cas-bridge.xethub.hf.co"} {
				if err := sys.NeedHost(h); err != nil {
					return err
				}
			}
			ready = true
		}
		if err := s.acct.Run("mkdir", "-p", "--", target); err != nil {
			return err
		}
		u.Warn("%s: fetching from %s; files already on disk are only verified", f.Dir, f.Repo)

		args := []string{"download", f.Repo, "--local-dir", target}
		if f.Revision != "" {
			args = append(args, "--revision", f.Revision)
		}
		for _, p := range f.Files {
			args = append(args, "--include", p)
		}
		if err := s.acct.Run("hf", args...); err != nil {
			return err
		}
		if err := s.acct.Run("touch", "--", marker); err != nil {
			return err
		}
		if err := s.owedBy(llamaSwap).mark(); err != nil {
			return err
		}
		u.OK("%s: downloaded", f.Dir)
	}

	// Commands run without a shell, so a mistyped file name is not caught
	// by a glob failing; it surfaces as a model that never becomes healthy.
	// Catch it here instead.
	for _, p := range s.Cat.ReferencedModelPaths() {
		if !s.acct.Exists(filepath.Join(modelsDir, p)) {
			u.Warn("A model command refers to %s/%s, which is not on disk.", catalog.ContainerModels, p)
		}
	}
	return nil
}

// --------------------------------------------------------------- key, config

// readKey returns the API key, or "" when there is none yet.
func (s *Stack) readKey() string {
	raw, err := s.acct.ReadFile(s.Cat.Paths.KeyFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// ensureKey generates the key once. A re-run never rotates it; delete the
// file to get a new one. It is created on the box and never leaves the
// service user's home.
func (s *Stack) ensureKey() error {
	if !s.Cat.Settings.Auth || s.readKey() != "" {
		return nil
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	key := "sk-gabija-" + hex.EncodeToString(buf) + "\n"
	if err := s.acct.WriteFile(s.Cat.Paths.KeyFile, []byte(key), 0o600); err != nil {
		return err
	}
	s.UI.OK("Generated an API key (show it with 'gabija key')")
	return nil
}

func (s *Stack) installConfig() error {
	u, set, cfg := s.UI, s.Cat.Settings, s.Cat.Paths.ConfigFile
	u.Say("llama-swap config")

	key := ""
	if set.Auth {
		key = s.readKey()
	} else if !strings.HasPrefix(set.Listen, "127.") && !strings.HasPrefix(set.Listen, "localhost:") {
		u.Warn("auth is off and listening on %s: anyone who can reach this box can use it.", set.Listen)
	}
	rendered := []byte(s.Cat.Render(key))

	// A config from before gabija managed this box was written by hand.
	// Keep one copy so nothing in it is lost when the generated file
	// replaces it.
	if old, err := s.acct.ReadFile(cfg); err == nil &&
		!bytes.HasPrefix(old, []byte(catalog.GeneratedHeader)) && !s.acct.Exists(cfg+".pre-gabija") {
		if err := s.acct.Run("cp", "-p", "--", cfg, cfg+".pre-gabija"); err != nil {
			return err
		}
		u.Warn("Existing hand-written config saved as %s.pre-gabija", cfg)
	}

	wrote, err := s.acct.WriteFileIfChanged(cfg, rendered, 0o600)
	if err != nil {
		return err
	}
	if wrote {
		if err := s.owedBy(llamaSwap).mark(); err != nil {
			return err
		}
		u.OK("Updated %s (%d models)", cfg, len(s.Cat.Serves))
	} else {
		u.OK("Unchanged (%d models)", len(s.Cat.Serves))
	}
	return nil
}

// unitContent is the service definition. It is a user unit, not a system
// one: llama-swap launches rootless containers, which live in the service
// user's session. User units have no network-online target, so Restart
// covers a start that races the network at boot.
func unitContent(c *catalog.Catalog) string {
	return fmt.Sprintf(`[Unit]
Description=llama-swap model router (managed by gabija)

[Service]
ExecStart=%s --config %s --listen %s
Restart=on-failure
RestartSec=3
Environment=PATH=/usr/local/bin:/usr/bin:/bin

[Install]
WantedBy=default.target
`, c.Paths.LlamaSwapBin, c.Paths.ConfigFile, c.Settings.Listen)
}

func (s *Stack) installUnit() error {
	wrote, err := s.acct.WriteFileIfChanged(s.Cat.Paths.UnitFile, []byte(unitContent(s.Cat)), 0o644)
	if err != nil {
		return err
	}
	// Every time, and not only when it was written: a run stopped between
	// the two would leave systemd with the old one.
	if err := s.acct.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if !wrote {
		return nil
	}
	s.UI.OK("Updated the service unit")
	return s.owedBy(llamaSwap).mark()
}

func (s *Stack) active() bool {
	return s.acct.Succeeds("systemctl", "--user", "is-active", unit)
}

func (s *Stack) ensureService() error {
	u, restart := s.UI, s.owedBy(llamaSwap)
	u.Say("Service")

	if !s.acct.Succeeds("systemctl", "--user", "is-enabled", unit) {
		if _, err := s.acct.Output("systemctl", "--user", "enable", unit); err != nil {
			return err
		}
	}

	told := "Running; nothing changed"
	switch {
	case !s.active():
		if err := s.acct.Run("systemctl", "--user", "start", unit); err != nil {
			return err
		}
		told = "Started"
	case restart.is():
		// Unloads whatever model is in memory; the next request loads it
		// again.
		if err := s.acct.Run("systemctl", "--user", "restart", unit); err != nil {
			return err
		}
		told = "Restarted to pick up changes"
	}
	if err := restart.done(); err != nil {
		return err
	}

	if !staysUp(func() (string, bool) {
		return mainPID(s.acct.Output, "--user", unit), answersAt(s.Cat.Settings.LocalAddress())
	}, aSecond) {
		return errors.New("llama-swap does not stay up, or does not answer. See 'gabija logs'")
	}
	u.OK("%s", told)
	return nil
}

func (s *Stack) summary() {
	set := s.Cat.Settings
	s.UI.Done("Serving %d models at http://<this-box>:%s/v1", len(s.Cat.Serves), set.Port())
	if set.DefaultModel != "" {
		s.UI.Line("Clients can ask for the model 'default' (currently %s).", set.DefaultModel)
	}
	if set.Auth {
		s.UI.Line("API key: gabija key")
	}
	fmt.Fprintln(s.UI.Out)
}

// --------------------------------------------------------------------- status

// Status shows what is declared, what is on disk and what is running.
func (s *Stack) Status(version string) error {
	u, set, p := s.UI, s.Cat.Settings, s.Cat.Paths

	u.Say("gabija %s", version)
	u.Line("channel: %s", s.Cat.ChannelSource)

	u.Say("Service")
	acct, err := sys.LookupAccount(set.ServiceUser)
	if errors.Is(err, sys.ErrNoAccount) {
		u.Warn("Service user '%s' does not exist. Run 'gabija setup'.", set.ServiceUser)
		return nil
	}
	if err != nil {
		return err
	}
	s.acct = acct

	if s.active() {
		u.OK("llama-swap is running on %s", set.Listen)
	} else {
		u.Warn("llama-swap is not running (start it with 'gabija apply')")
	}
	have := s.installedLlamaSwap()
	if have == "" {
		have = "version not recorded"
	}
	u.Line("   llama-swap %s (channel wants %s)", have, set.LlamaSwapVersion)

	key := ""
	if set.Auth {
		key = s.readKey()
	}
	if old, err := acct.ReadFile(p.ConfigFile); err == nil && bytes.Equal(old, []byte(s.Cat.Render(key))) {
		u.OK("Config matches what is declared")
	} else {
		u.Warn("Config differs from what is declared; run 'gabija apply'")
	}

	u.Say("Engines")
	for _, eng := range s.Cat.ActiveEngines() {
		img := s.Cat.Engines[eng].Image
		id := s.imageID(img)
		if id == "" {
			u.Warn("%s: %s (not pulled)", eng, img)
			continue
		}
		u.OK("%s: %s", eng, img)
		digest, err := acct.Output("podman", "image", "inspect", "--format", "{{index .RepoDigests 0}}", img)
		if err != nil || digest == "" {
			digest = fmt.Sprintf("%.12s", id)
		}
		u.Line("   %s", digest)
	}

	u.Say("Models")
	for _, sv := range s.Cat.Serves {
		mark := ""
		if sv.Name == set.DefaultModel {
			mark = "  <- default"
		}
		u.Line("%-34s %-8s %s%s", sv.Name, sv.Engine, sv.Source, mark)
	}

	u.Say("Disk (%s)", p.ModelsDir)
	for _, dir := range s.Cat.UsedModelDirs() {
		full := filepath.Join(p.ModelsDir, dir)
		size := "missing"
		if acct.Succeeds("test", "-d", full) {
			size = s.diskUsage(full)
		}
		u.Line("%-8s %s", size, dir)
	}
	if unused := s.unusedModelDirs(); len(unused) > 0 {
		u.Warn("%d unused model directories; 'gabija prune' can remove them.", len(unused))
	}
	s.fintanStatus()
	s.reachStatus()
	s.searxngStatus()
	return nil
}

func (s *Stack) diskUsage(path string) string {
	out, _ := s.acct.Output("du", "-sh", "--", path)
	size, _, _ := strings.Cut(out, "\t")
	return size
}

// ---------------------------------------------------------------------- prune

// unusedModelDirs are the directories in the models directory that nothing
// declared uses.
func (s *Stack) unusedModelDirs() []string {
	out, _ := s.acct.Output("find", s.Cat.Paths.ModelsDir, "-mindepth", "1", "-maxdepth", "1",
		"-type", "d", "-not", "-name", ".*", "-not", "-name", lostFound, "-printf", `%f\n`)
	return subtract(strings.Split(out, "\n"), s.Cat.UsedModelDirs())
}

func subtract(all, used []string) []string {
	skip := map[string]bool{}
	for _, u := range used {
		skip[u] = true
	}
	var out []string
	for _, a := range all {
		if a != "" && !skip[a] {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// staleImages picks, from 'ID NAME SIZE' lines, the images whose ID is not
// one to keep.
func staleImages(lines, keep []string) []string {
	kept := map[string]bool{}
	for _, k := range keep {
		kept[strings.TrimPrefix(k, "sha256:")] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		id, _, _ := strings.Cut(line, " ")
		if !kept[strings.TrimPrefix(id, "sha256:")] {
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

// Prune removes model directories and engine images nothing uses, after
// asking. Superseded models stay on disk until someone asks: a model the
// channel dropped may still be one this box's owner wants back.
func (s *Stack) Prune() error {
	acct, err := s.account()
	if err != nil {
		return err
	}
	u, modelsDir := s.UI, s.Cat.Paths.ModelsDir

	u.Say("Model directories nothing uses")
	dirs := s.unusedModelDirs()
	if len(dirs) == 0 {
		u.OK("None")
	} else {
		for _, d := range dirs {
			u.Line("%-8s %s", s.diskUsage(filepath.Join(modelsDir, d)), d)
		}
		yes, err := u.Ask("Delete these %d directories from %s?", len(dirs), modelsDir)
		if err != nil {
			return err
		}
		if yes {
			for _, d := range dirs {
				// Deleted as the service user, which can remove only
				// what it owns.
				if err := acct.Run("rm", "-rf", "--", filepath.Join(modelsDir, d)); err != nil {
					return err
				}
				u.OK("Removed %s", d)
			}
		}
	}

	u.Say("Engine images nothing uses")
	var keep []string
	for _, eng := range s.Cat.ActiveEngines() {
		if id := s.imageID(s.Cat.Engines[eng].Image); id != "" {
			keep = append(keep, id)
		}
	}
	listing, err := acct.Output("podman", "images", "--no-trunc", "--format", "{{.Id}} {{.Repository}}:{{.Tag}} {{.Size}}")
	if err != nil {
		return err
	}
	stale := staleImages(strings.Split(listing, "\n"), keep)
	if len(stale) == 0 {
		u.OK("None")
		return nil
	}
	for _, line := range stale {
		_, desc, _ := strings.Cut(line, " ")
		u.Line("%s", desc)
	}
	yes, err := u.Ask("Remove these %d images?", len(stale))
	if err != nil || !yes {
		return err
	}
	for _, line := range stale {
		id, desc, _ := strings.Cut(line, " ")
		if !acct.Succeeds("podman", "rmi", id) {
			u.Warn("Could not remove %s (in use by a running model?)", desc)
		}
	}
	u.OK("Removed")
	return nil
}

// --------------------------------------------------------- key, shell, logs

// Key returns the API key clients must send.
func (s *Stack) Key() (string, error) {
	if !s.Cat.Settings.Auth {
		return "", errors.New("auth is off: this box does not require an API key")
	}
	if _, err := s.account(); err != nil {
		return "", err
	}
	key := s.readKey()
	if key == "" {
		return "", errors.New("no key yet. Run 'gabija apply'")
	}
	return key, nil
}

// Shell runs a throwaway container with the same GPU access and models
// mount the served models get: for benchmarks, listing devices, or trying a
// command by hand before writing it into a model file.
func (s *Stack) Shell(engine string, command []string) error {
	acct, err := s.account()
	if err != nil {
		return err
	}
	eng, ok := s.Cat.Engines[engine]
	if !ok {
		var names []string
		for n := range s.Cat.Engines {
			names = append(names, n)
		}
		sort.Strings(names)
		return fmt.Errorf("no engine '%s'. Defined: %s", engine, strings.Join(names, " "))
	}
	if len(command) == 0 {
		command = []string{"bash"}
	}
	args := []string{"run", "--rm"}
	if s.UI.Interactive() {
		args = append(args, "-it")
	}
	args = append(args, "--network", "host")
	args = append(args, catalog.GPUPodmanArgs...)
	args = append(args, eng.Podman...)
	args = append(args, "-v", s.Cat.Paths.ModelsDir+":"+catalog.ContainerModels+":ro", eng.Image)
	args = append(args, command...)

	// The one command that keeps the terminal: the person types into it.
	cmd := acct.Command("podman", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return ExitStatus(exit.ExitCode())
	}
	return err
}

// ExitStatus is the exit code of a command run on the person's behalf. The
// command has already said what went wrong, so gabija passes the code on and
// adds nothing.
type ExitStatus int

func (e ExitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// Logs follows the llama-swap log. It replaces this process, so the pager
// and Ctrl-C behave as journalctl's own.
func Logs() error {
	return follow("_SYSTEMD_USER_UNIT=" + unit)
}

// follow hands the terminal to journalctl for the units matched.
func follow(match ...string) error {
	path, err := exec.LookPath("journalctl")
	if err != nil {
		return err
	}
	return syscall.Exec(path, append(append([]string{"journalctl"}, match...), "-f"), os.Environ())
}
