// SPDX-License-Identifier: AGPL-3.0-or-later

// Package catalog loads what a box should run: its settings, which engines
// exist, what to download and what to serve. It reads the channel and the
// box's own directory and touches nothing else, so it works on any machine.
package catalog

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// ContainerModels is where the models directory is mounted in every
// container, so model files never mention where a particular box keeps them.
const ContainerModels = "/models"

// GPUPodmanArgs go to every container that touches the GPU. keep-groups
// carries the service user's render/video membership into the container's
// user namespace, which is the only way a rootless container can open
// /dev/kfd.
var GPUPodmanArgs = []string{
	"--device", "/dev/dri", "--device", "/dev/kfd",
	"--group-add", "keep-groups", "--security-opt", "seccomp=unconfined",
}

// Engine is a named container image that can serve a model, plus any podman
// arguments it needs.
type Engine struct {
	Image  string   `toml:"image"`
	Podman []string `toml:"podman"`
}

// Fetch says what to download from Hugging Face into a directory under the
// models directory. No Files means the whole repository.
type Fetch struct {
	Dir      string   `toml:"dir"`
	Repo     string   `toml:"repo"`
	Revision string   `toml:"revision"`
	Files    []string `toml:"files"`
	// GB is about how large it is, for telling somebody before it starts.
	GB int `toml:"gb"`
}

// Serve declares a model clients can ask for by Name. Command is what runs
// inside the engine's container, one argument group per line. llama-swap
// runs it without a shell: no globs, no quotes spanning lines.
//
// An entry without a Command adjusts the one already declared under its
// Name: the fields it sets replace that entry's, and the rest stand.
type Serve struct {
	Name    string   `toml:"name"`
	Engine  string   `toml:"engine"`
	TTL     *int     `toml:"ttl"`
	Check   string   `toml:"check"`
	Podman  []string `toml:"podman"`
	Context int      `toml:"context"`
	// CompactAt is how full the context is, in percent, when clients
	// condense a conversation. It is for clients alone: the server is not
	// told. Zero leaves it to each client.
	CompactAt int    `toml:"compact_at"`
	Command   string `toml:"command"`
	// Restricted marks a model that fintan keeps from everyone but the
	// box's operator until the operator offers it to a person. It says
	// nothing to the model server, which serves it to whoever holds its
	// key.
	Restricted *bool `toml:"restricted"`

	// Lines is Command with the context filled in and comments, blank lines
	// and stray continuation backslashes removed. Source is the file that declared the entry.
	Lines  []string `toml:"-"`
	Source string   `toml:"-"`
	// own says the box's own directory declared or adjusted it.
	own bool
}

// projectorFlags are the ways llama-server is given the file that lets a
// model see.
var projectorFlags = []string{"--mmproj", "-mm", "--mmproj-url", "-mmu"}

// Sees reports whether the server is started with a vision projector, which
// is what decides whether the model takes pictures.
func (s *Serve) Sees() bool {
	for _, line := range s.Lines {
		if slices.ContainsFunc(strings.Fields(line), func(arg string) bool { return slices.Contains(projectorFlags, arg) }) {
			return true
		}
	}
	return false
}

// ContextMacro in a command stands for the entry's context. The size is
// wanted twice, by the server on its command line and by clients in their
// configuration, and written twice it is changed in one place and not the
// other.
const ContextMacro = "${CONTEXT}"

var contextFlagRE = regexp.MustCompile(`(?:^|\s)(?:-c|--ctx-size|--context)[ =](\d+)(?:\s|$)`)

// statedContext is the context size a command asks its server for in so
// many words, if it does.
func statedContext(lines []string) (int, bool) {
	for _, l := range lines {
		if m := contextFlagRE.FindStringSubmatch(l); m != nil {
			n, err := strconv.Atoi(m[1])
			return n, err == nil
		}
	}
	return 0, false
}

type modelFile struct {
	// Optional keeps a channel's model off every box but those that name
	// it in models or extra_models.
	Optional bool    `toml:"optional"`
	Fetch    []Fetch `toml:"fetch"`
	Serve    []Serve `toml:"serve"`
}

// Catalog is everything declared for one box after layering.
type Catalog struct {
	Settings Settings
	Paths    Paths
	Engines  map[string]Engine
	Fetches  []Fetch
	Serves   []*Serve // in declaration order; a later same-named entry replaces in place

	// ChannelSource says where the channel came from: "built-in" or a
	// directory.
	ChannelSource string
	// LocalDir is the box's own directory, where its settings were read
	// from.
	LocalDir string
	// Warnings are declarations that load but probably are not what was meant.
	Warnings []string
	// optional is each model the channel has that this box did not turn
	// on, with the name of its file.
	optional map[string]string
}

// Options say where to read from. Builtin is the channel compiled into the
// binary. LocalDir is the box's own directory and may not exist.
// ChannelDir, when set, replaces both the built-in channel and whatever the
// box's settings name.
type Options struct {
	Builtin    fs.FS
	LocalDir   string
	ChannelDir string
}

var (
	nameRE     = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	fetchDirRE = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
)

// Load reads settings, engines and models from the channel first and the
// box's own directory second, the later layer winning by name.
func Load(o Options) (*Catalog, error) {
	c := &Catalog{Settings: Defaults(), Engines: map[string]Engine{}, LocalDir: o.LocalDir, optional: map[string]string{}}

	localSettings := filepath.Join(o.LocalDir, "gabija.toml")
	localRaw, err := os.ReadFile(localSettings)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	// Which channel to read is itself a local setting, so it has to be
	// known before the channel layer can be applied.
	channelDir := o.ChannelDir
	if channelDir == "" && localRaw != nil {
		var peek struct {
			Channel string `toml:"channel"`
		}
		if err := toml.Unmarshal(localRaw, &peek); err != nil {
			return nil, tomlError(localSettings, err)
		}
		channelDir = peek.Channel
	}
	channel, label := o.Builtin, "channel"
	c.ChannelSource = "built-in"
	if channelDir != "" {
		channel, label = os.DirFS(channelDir), channelDir
		c.ChannelSource = channelDir
	}

	raw, err := fs.ReadFile(channel, "channel.toml")
	if err != nil {
		return nil, fmt.Errorf("no channel at %s (channel.toml missing)", c.ChannelSource)
	}
	if err := decode(raw, path.Join(label, "channel.toml"), &c.Settings); err != nil {
		return nil, err
	}
	channelDefault := c.Settings.DefaultModel
	if c.Settings.Channel != "" {
		return nil, fmt.Errorf("%s: a channel cannot set 'channel'; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.Fintan != nil {
		return nil, fmt.Errorf("%s: a channel cannot set [fintan]; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.Reach != nil {
		return nil, fmt.Errorf("%s: a channel cannot set [reach]; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.SearXNG {
		return nil, fmt.Errorf("%s: a channel cannot turn on searxng; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.RequestCaptures {
		return nil, fmt.Errorf("%s: a channel cannot turn on request_captures; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.RunsFintan() {
		return nil, fmt.Errorf("%s: a channel cannot turn on fintan; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	if c.Settings.FintanContainers {
		return nil, fmt.Errorf("%s: a channel cannot turn on fintan_containers; that belongs in a box's own gabija.toml", path.Join(label, "channel.toml"))
	}
	for key, value := range map[string]string{"llama_swap_version": c.Settings.LlamaSwapVersion, "fintan_version": c.Settings.FintanVersion} {
		if !isPinned(value) {
			return nil, fmt.Errorf("%s: %s %q names no archive; append @sha256: and the hash of its linux_amd64 archive", path.Join(label, "channel.toml"), key, value)
		}
	}
	if localRaw != nil {
		if err := decode(localRaw, localSettings, &c.Settings); err != nil {
			return nil, err
		}
	}
	if err := c.Settings.validate(); err != nil {
		return nil, err
	}
	c.Paths = c.Settings.paths()
	c.loadReachPort()

	if err := c.loadEngines(channel, "engines.toml", path.Join(label, "engines.toml")); err != nil {
		return nil, err
	}
	if o.LocalDir != "" {
		if err := c.loadEngines(os.DirFS(o.LocalDir), "engines.toml", filepath.Join(o.LocalDir, "engines.toml")); err != nil {
			return nil, err
		}
	}

	// models, when set, narrows the channel to the named model files. A
	// box's own models are always on: putting one there is already the
	// opt-in.
	channelModels, err := fs.Glob(channel, "models/*.toml")
	if err != nil {
		return nil, err
	}
	sort.Strings(channelModels)
	seen := map[string]bool{}
	for _, f := range channelModels {
		base := strings.TrimSuffix(path.Base(f), ".toml")
		seen[base] = true
		mf, err := readModels(channel, f, path.Join(label, f))
		if err != nil {
			return nil, err
		}
		named := slices.Contains(c.Settings.Models, base) || slices.Contains(c.Settings.ExtraModels, base)
		if !named && (mf.Optional || len(c.Settings.Models) > 0) {
			if mf.Optional {
				for _, s := range mf.Serve {
					c.optional[s.Name] = base
				}
			}
			continue
		}
		if err := c.addModels(mf, path.Join(label, f), false); err != nil {
			return nil, err
		}
	}
	for _, list := range []struct {
		setting string
		names   []string
	}{{"models", c.Settings.Models}, {"extra_models", c.Settings.ExtraModels}} {
		for _, m := range list.names {
			if !seen[m] {
				c.warn("%s lists %q, but the channel has no models/%s.toml", list.setting, m, m)
			}
		}
	}
	if o.LocalDir != "" {
		local := os.DirFS(o.LocalDir)
		localModels, _ := fs.Glob(local, "models/*.toml")
		sort.Strings(localModels)
		for _, f := range localModels {
			at := filepath.Join(o.LocalDir, f)
			mf, err := readModels(local, f, at)
			if err != nil {
				return nil, err
			}
			if err := c.addModels(mf, at, true); err != nil {
				return nil, err
			}
		}
	}

	c.dropWithoutEngine()
	if len(c.Serves) == 0 {
		return nil, fmt.Errorf("no models to serve; check 'models' in %s against the channel's model files", localSettings)
	}
	for _, s := range c.Serves {
		// Checked once layering is done: an entry a later file replaced or
		// adjusted is not worth a warning.
		if n, ok := statedContext(s.Lines); ok && !strings.Contains(s.Command, ContextMacro) && s.Context > 0 && n != s.Context {
			c.warn("%s: model %q declares context = %d but its command asks the server for %d; clients are told the first and the server runs the second. Write %s in the command to keep them the same", s.Source, s.Name, s.Context, n, ContextMacro)
		}
		if _, ok := c.Engines[s.Engine]; !ok {
			return nil, fmt.Errorf("%s: model %q uses engine %q, which no engines.toml defines", s.Source, s.Name, s.Engine)
		}
	}
	c.settleDefault(channelDefault, localSettings)
	if c.Settings.RunsFintan() {
		if _, err := c.FintanSettings(); err != nil {
			return nil, fmt.Errorf("%s: %w", localSettings, err)
		}
		if c.Settings.SearXNG && !c.RunsSearXNG() {
			c.Warnings = append(c.Warnings, "searxng is on but [fintan.search] names a search service of your own, so gabija's is not started")
		}
		if c.Settings.FintanContainers && !c.RunsContainers() {
			c.Warnings = append(c.Warnings, "fintan_containers is on but [fintan.containers] names a socket of your own, so gabija starts nothing to answer there")
		}
		if _, own := c.Settings.Fintan["containers"]; own && !c.Settings.FintanContainers {
			c.Warnings = append(c.Warnings, "[fintan.containers] is set but fintan_containers is not on; fintan's account has no podman of its own, so without a socket there fintan will not start")
		}
	} else {
		if c.Settings.Fintan != nil {
			c.Warnings = append(c.Warnings, "[fintan] is set but install_fintan is not, so fintan is not installed")
		}
		if c.Settings.Reach != nil {
			c.Warnings = append(c.Warnings, "[reach] is set but install_fintan is not, so there is nothing to reach and it is left alone")
		}
		if c.Settings.SearXNG {
			c.Warnings = append(c.Warnings, "searxng is on but install_fintan is not, so nothing would search through it and it is not started")
		}
		if c.Settings.FintanContainers {
			c.Warnings = append(c.Warnings, "fintan_containers is on but install_fintan is not, so there is nothing to run containers for")
		}
	}
	return c, nil
}

func (c *Catalog) loadEngines(fsys fs.FS, name, label string) error {
	raw, err := fs.ReadFile(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	engines := map[string]Engine{}
	if err := decode(raw, label, &engines); err != nil {
		return err
	}
	for name, e := range engines {
		if !nameRE.MatchString(name) {
			return fmt.Errorf("%s: bad engine name %q", label, name)
		}
		if e.Image == "" {
			return fmt.Errorf("%s: engine %q needs an image", label, name)
		}
		c.Engines[name] = e
	}
	return nil
}

func (c *Catalog) warn(format string, a ...any) {
	c.Warnings = append(c.Warnings, fmt.Sprintf(format, a...))
}

// What a box says for itself outlives what it was said about: an update
// brings another channel, and a model or an engine it named may be gone. No
// command can be run on a box whose files do not load, the one that would
// put it right included, so such a line is set aside with a warning. The
// channel's own files are held to more, since nobody but its author can
// put them right.

// dropWithoutEngine sets aside the box's own models whose engine nothing
// defines any more.
func (c *Catalog) dropWithoutEngine() {
	c.Serves = slices.DeleteFunc(c.Serves, func(s *Serve) bool {
		_, ok := c.Engines[s.Engine]
		if ok || !s.own {
			return false
		}
		c.warn("%s: model %q uses engine %q, which no engines.toml defines, so it is not served", s.Source, s.Name, s.Engine)
		return true
	})
}

// settleDefault makes sure the default is a model this box serves. It may
// not be: the box named one that is gone, or the channel's pick moved to
// one the box did not enable.
func (c *Catalog) settleDefault(channels, settings string) {
	want := c.Settings.DefaultModel
	if want == "" || c.Serve(want) != nil {
		return
	}
	got := c.Serves[0].Name
	if c.Serve(channels) != nil {
		got = channels
	}
	c.Settings.DefaultModel = got
	how := "enable it, or set default_model in " + settings
	if base := c.optional[want]; base != "" {
		how = fmt.Sprintf("add %q to extra_models in %s to have it", base, settings)
	}
	c.warn("default_model is %q, which this box does not serve, so 'default' is %q; %s", want, got, how)
}

func readModels(fsys fs.FS, name, label string) (modelFile, error) {
	var mf modelFile
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return mf, err
	}
	return mf, decode(raw, label, &mf)
}

// addModels takes in one model file. own says it is the box's own.
func (c *Catalog) addModels(mf modelFile, label string, own bool) error {
	for _, f := range mf.Fetch {
		// Dir is joined onto the models directory and is what prune
		// deletes, so it must not be able to climb out of it.
		if !fetchDirRE.MatchString(f.Dir) || strings.Contains(f.Dir, "..") {
			return fmt.Errorf("%s: bad fetch directory %q (relative path, no '..')", label, f.Dir)
		}
		if f.Repo == "" {
			return fmt.Errorf("%s: fetch %q needs a repo", label, f.Dir)
		}
		if !slices.ContainsFunc(c.Fetches, func(o Fetch) bool { return o.record() == f.record() }) {
			c.Fetches = append(c.Fetches, f)
		}
	}

	for i := range mf.Serve {
		s := mf.Serve[i]
		if !nameRE.MatchString(s.Name) {
			return fmt.Errorf("%s: bad model name %q", label, s.Name)
		}
		at := slices.IndexFunc(c.Serves, func(o *Serve) bool { return o.Name == s.Name })
		if strings.TrimSpace(s.Command) == "" {
			// No command: this adjusts the entry already declared under the
			// name, so a box can change one thing about a channel model
			// without keeping its own copy of the command to fall behind.
			if at < 0 && own {
				if base := c.optional[s.Name]; base != "" {
					c.warn("%s adjusts %q, which is optional and not turned on; add %q to extra_models in gabija.toml to have it", label, s.Name, base)
				} else {
					c.warn("%s adjusts %q, which no enabled model file declares (the channel may have dropped it), so it does nothing", label, s.Name)
				}
				continue
			}
			if at < 0 {
				return fmt.Errorf("%s: serve %q has no command, and no earlier model file declares that name for it to adjust", label, s.Name)
			}
			base := *c.Serves[at]
			if s.Engine != "" {
				base.Engine = s.Engine
			}
			if s.TTL != nil {
				base.TTL = s.TTL
			}
			if s.Check != "" {
				base.Check = s.Check
			}
			if s.Podman != nil {
				base.Podman = s.Podman
			}
			if s.Restricted != nil {
				base.Restricted = s.Restricted
			}
			if s.Context != 0 {
				base.Context = s.Context
			}
			if s.CompactAt != 0 {
				base.CompactAt = s.CompactAt
			}
			base.Source = c.Serves[at].Source + ", adjusted in " + label
			s = base
		} else {
			if s.Engine == "" {
				return fmt.Errorf("%s: serve %q needs an engine", label, s.Name)
			}
			s.Source = label
		}
		s.own = own
		if s.TTL == nil {
			ttl := c.Settings.DefaultTTL
			s.TTL = &ttl
		} else if *s.TTL < 0 {
			return fmt.Errorf("%s: serve %q: ttl must not be negative", label, s.Name)
		}
		if s.Context < 0 {
			return fmt.Errorf("%s: serve %q: context must not be negative", label, s.Name)
		}
		if s.CompactAt != 0 {
			if s.CompactAt < 10 || s.CompactAt > 95 {
				return fmt.Errorf("%s: serve %q: compact_at is a percentage of the context, from 10 to 95", label, s.Name)
			}
			if s.Context == 0 {
				return fmt.Errorf("%s: serve %q: compact_at is a share of the context, so the entry needs a context", label, s.Name)
			}
		}
		uses := strings.Contains(s.Command, ContextMacro)
		if uses && s.Context == 0 {
			return fmt.Errorf("%s: serve %q: the command uses %s, so the entry needs a context", label, s.Name, ContextMacro)
		}
		s.Lines = commandLines(strings.ReplaceAll(s.Command, ContextMacro, strconv.Itoa(s.Context)))
		if len(s.Lines) == 0 {
			return fmt.Errorf("%s: serve %q has an empty command", label, s.Name)
		}

		if at >= 0 {
			c.Serves[at] = &s
		} else {
			c.Serves = append(c.Serves, &s)
		}
	}
	return nil
}

var trailingRE = regexp.MustCompile(`\s*\\?\s*$`)

// commandLines turns an authored command into argument lines. Authors write
// plain lines; continuation backslashes are added at render time. Comment
// and blank lines are dropped, and a stray trailing backslash (from pasting
// an existing command) is forgiven.
func commandLines(command string) []string {
	var out []string
	for _, line := range strings.Split(command, "\n") {
		line = strings.TrimLeft(line, " \t\r")
		line = trailingRE.ReplaceAllString(line, "")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// decode is strict: a key gabija does not know is far more often a typo than
// something to ignore, and a silently dropped setting is hard to find.
func decode(raw []byte, label string, v any) error {
	d := toml.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return tomlError(label, err)
	}
	return nil
}

func tomlError(label string, err error) error {
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		return fmt.Errorf("%s: unknown key:\n%s", label, strict.String())
	}
	var dec *toml.DecodeError
	if errors.As(err, &dec) {
		return fmt.Errorf("%s:\n%s", label, dec.String())
	}
	return fmt.Errorf("%s: %w", label, err)
}

// Serve returns the entry served under name, or nil.
func (c *Catalog) Serve(name string) *Serve {
	for _, s := range c.Serves {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// ActiveEngines are the engines at least one served model uses, sorted.
func (c *Catalog) ActiveEngines() []string {
	var out []string
	for _, s := range c.Serves {
		if !slices.Contains(out, s.Engine) {
			out = append(out, s.Engine)
		}
	}
	sort.Strings(out)
	return out
}

var (
	modelPathRE   = regexp.MustCompile(regexp.QuoteMeta(ContainerModels) + `/\S+`)
	valueSuffixRE = regexp.MustCompile(`:[0-9.]+$`)
)

// ReferencedModelPaths are the paths under the container's models mount that
// served commands refer to, relative to the models directory. Some flags
// append a value to a path (an adapter and its scale, 'file.gguf:1.5'); that
// is not part of the file name.
func (c *Catalog) ReferencedModelPaths() []string {
	var out []string
	for _, s := range c.Serves {
		for _, line := range s.Lines {
			for _, m := range modelPathRE.FindAllString(line, -1) {
				p := strings.TrimPrefix(m, ContainerModels+"/")
				p = valueSuffixRE.ReplaceAllString(p, "")
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// UsedModelDirs are the top-level directories under the models directory
// that are in use: anything a fetch fills, and anything a served command
// reads. The second half keeps prune away from models that were copied in by
// hand and never fetched.
func (c *Catalog) UsedModelDirs() []string {
	var out []string
	add := func(p string) {
		top, _, _ := strings.Cut(p, "/")
		if top != "" && !slices.Contains(out, top) {
			out = append(out, top)
		}
	}
	for _, f := range c.Fetches {
		add(f.Dir)
	}
	for _, p := range c.ReferencedModelPaths() {
		add(p)
	}
	sort.Strings(out)
	return out
}

// record is a fetch's declaration as one string. Two fetches with the same
// record are the same download.
func (f Fetch) record() string {
	repo := f.Repo
	if f.Revision != "" {
		repo += "@" + f.Revision
	}
	return strings.Join(append([]string{f.Dir, repo}, f.Files...), "\t")
}

// Marker is the name of the file a finished fetch leaves in its directory.
// It is a hash of the declaration, so changing the repo, revision or files
// changes the name and the fetch runs again, while an unchanged one is
// skipped without touching the network. Files on disk are no evidence of
// completion: an interrupted download leaves some.
func (f Fetch) Marker() string {
	sum := sha256.Sum256([]byte(f.record()))
	return fmt.Sprintf(".gabija-fetch-%x", sum[:6])
}
