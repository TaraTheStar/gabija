// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TaraTheStar/gabija"
)

// write lays files out under dir; keys are relative paths.
func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The models directory is pinned so the rendered config does not depend on
// whether the machine running the tests has the service user.
const pinned = "models_dir = \"/home/llama/models\"\n"

func fixture(t *testing.T) (channel, local string) {
	t.Helper()
	channel, local = t.TempDir(), t.TempDir()
	write(t, channel, map[string]string{
		"channel.toml": "default_model = \"alpha\"\n",
		"engines.toml": `
[vulkan]
image = "registry.example/img:vulkan"

[other]
image  = "registry.example/img:other"
podman = ["--ipc=host"]
`,
		"models/alpha.toml": `
[[fetch]]
dir   = "alpha"
repo  = "example/alpha-GGUF"
files = ["*.gguf"]

[[serve]]
name    = "alpha"
engine  = "vulkan"
command = '''
  # a comment, then a pasted line with a trailing backslash
  llama-server \
  -m /models/alpha/a.gguf
  --port ${PORT}
'''
`,
		"models/beta.toml": `
[[serve]]
name    = "beta"
engine  = "other"
ttl     = 0
check   = "/ready"
podman  = ["-e", "X=1"]
command = "srv --model /models/handplaced/b.gguf:1.5 --port ${PORT}"
`,
	})
	write(t, local, map[string]string{"gabija.toml": pinned})
	return channel, local
}

func load(t *testing.T, channel, local string) *Catalog {
	t.Helper()
	c, err := Load(Options{ChannelDir: channel, LocalDir: local})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func names(c *Catalog) string {
	var out []string
	for _, s := range c.Serves {
		out = append(out, s.Name)
	}
	return strings.Join(out, ",")
}

func TestChannelOnly(t *testing.T) {
	channel, local := fixture(t)
	c := load(t, channel, local)

	if got := names(c); got != "alpha,beta" {
		t.Errorf("serves = %s", got)
	}
	alpha, beta := c.Serve("alpha"), c.Serve("beta")
	if *alpha.TTL != 600 {
		t.Errorf("default ttl not applied: %d", *alpha.TTL)
	}
	if *beta.TTL != 0 || beta.Check != "/ready" {
		t.Errorf("per-model ttl and check lost: %d %q", *beta.TTL, beta.Check)
	}
	want := []string{"llama-server", "-m /models/alpha/a.gguf", "--port ${PORT}"}
	if strings.Join(alpha.Lines, "|") != strings.Join(want, "|") {
		t.Errorf("command lines = %q", alpha.Lines)
	}

	out := c.Render("<api key>")
	for _, must := range []string{
		"  \"alpha\":\n    aliases:\n      - \"default\"\n",
		"--port ${PORT}",
		":/models:ro",
		"        --ipc=host \\\n        -e X=1 \\\n",
		"apiKeys:\n  - \"<api key>\"\n",
	} {
		if !strings.Contains(out, must) {
			t.Errorf("rendered config lacks %q", must)
		}
	}
	for _, mustNot := range []string{"a comment", `\ \`, "  \"beta\":\n    aliases"} {
		if strings.Contains(out, mustNot) {
			t.Errorf("rendered config contains %q", mustNot)
		}
	}
	if out != load(t, channel, local).Render("<api key>") {
		t.Error("render is not deterministic")
	}

	if got := strings.Join(c.UsedModelDirs(), ","); got != "alpha,handplaced" {
		t.Errorf("used dirs = %s; prune must keep fetched and hand-placed ones", got)
	}
	if got := strings.Join(c.ReferencedModelPaths(), ","); got != "alpha/a.gguf,handplaced/b.gguf" {
		t.Errorf("referenced paths = %s; a value suffix is not part of a path", got)
	}
}

// The golden file pins the whole rendered config, so a change to what a box
// runs is one a reviewer sees.
func TestLocalLayer(t *testing.T) {
	channel, local := fixture(t)
	write(t, local, map[string]string{
		"engines.toml": "[vulkan]\nimage = \"registry.example/img:vulkan-testing\"\n",
		"models/mine.toml": `
[[serve]]
name    = "alpha"
engine  = "vulkan"
ttl     = 5
command = "llama-server -m /models/alpha/other.gguf --port ${PORT}"

[[serve]]
name    = "gamma"
engine  = "vulkan"
command = "llama-server -m /models/gamma/g.gguf --port ${PORT}"
`,
	})
	// The golden was rendered without the value suffix on beta's path.
	beta := filepath.Join(channel, "models/beta.toml")
	raw, _ := os.ReadFile(beta)
	os.WriteFile(beta, []byte(strings.Replace(string(raw), "b.gguf:1.5", "b.gguf", 1)), 0o644)

	c := load(t, channel, local)
	if got := names(c); got != "alpha,beta,gamma" {
		t.Errorf("serves = %s; a local model must replace in place and add at the end", got)
	}
	want, err := os.ReadFile("testdata/layered.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Render("<api key>"); got != string(want) {
		t.Errorf("rendered config differs from testdata/layered.yaml:\n%s", got)
	}
}

func TestContextIsWrittenOnce(t *testing.T) {
	channel, local := fixture(t)
	write(t, channel, map[string]string{"models/alpha.toml": `
[[serve]]
name    = "alpha"
engine  = "vulkan"
ttl     = 7
context = 4096
command = '''
llama-server
-m /models/alpha/a.gguf
-c ${CONTEXT}
--port ${PORT}
'''
`})
	c := load(t, channel, local)
	if got := strings.Join(c.Serve("alpha").Lines, " "); !strings.Contains(got, "-c 4096") || !strings.Contains(got, "${PORT}") {
		t.Errorf("lines = %q; the context is filled in and the port left for llama-swap", got)
	}

	// A box changes the one number, and both the server and what clients
	// are told follow. Everything else about the channel's entry stands.
	write(t, local, map[string]string{"models/mine.toml": "[[serve]]\nname = \"alpha\"\ncontext = 65536\n"})
	c = load(t, channel, local)
	a := c.Serve("alpha")
	if got := strings.Join(a.Lines, " "); a.Context != 65536 || !strings.Contains(got, "-c 65536") || !strings.Contains(got, "a.gguf") {
		t.Errorf("context = %d, lines = %q", a.Context, got)
	}
	if *a.TTL != 7 || a.Engine != "vulkan" {
		t.Errorf("the adjustment lost what it did not set: ttl %d, engine %q", *a.TTL, a.Engine)
	}
	if got := names(c); got != "alpha,beta" {
		t.Errorf("serves = %s; an adjustment adds nothing", got)
	}
	if len(c.Warnings) != 0 {
		t.Errorf("warnings: %q", c.Warnings)
	}
}

func TestAContextTheCommandContradictsWarns(t *testing.T) {
	channel, local := fixture(t)
	write(t, local, map[string]string{"models/mine.toml": `
[[serve]]
name    = "gamma"
engine  = "vulkan"
context = 8192
command = "llama-server -m /models/gamma/g.gguf -c 4096 --port ${PORT}"

[[serve]]
name    = "delta"
engine  = "vulkan"
context = 8192
command = "llama-server -m /models/gamma/g.gguf --ctx-size 8192 --port ${PORT}"
`})
	c := load(t, channel, local)
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "gamma") || !strings.Contains(c.Warnings[0], "4096") {
		t.Errorf("warnings = %q; only the entry whose two sizes differ should warn", c.Warnings)
	}
}

// Captures hold whole conversations, so a box keeps them only when its own
// file asks, and a channel cannot ask for every box at once.
func TestRequestCaptures(t *testing.T) {
	channel, local := fixture(t)
	if out := load(t, channel, local).Render(""); !strings.Contains(out, "\ncaptureBuffer: 0\n") {
		t.Errorf("captures are not off by default:\n%s", out)
	}

	write(t, local, map[string]string{"gabija.toml": pinned + "request_captures = true\n"})
	if out := load(t, channel, local).Render(""); !strings.Contains(out, "\ncaptureBuffer: 5\n") {
		t.Errorf("request_captures did not turn captures on:\n%s", out)
	}

	write(t, channel, map[string]string{"channel.toml": "default_model = \"alpha\"\nrequest_captures = true\n"})
	if _, err := Load(Options{ChannelDir: channel, LocalDir: local}); err == nil || !strings.Contains(err.Error(), "cannot turn on request_captures") {
		t.Errorf("a channel turned on request_captures: %v", err)
	}
}

func TestSettingsLayer(t *testing.T) {
	channel, local := fixture(t)

	write(t, local, map[string]string{"gabija.toml": pinned + "models = [\"alpha\"]\n"})
	if got := names(load(t, channel, local)); got != "alpha" {
		t.Errorf("models did not narrow the channel: %s", got)
	}

	// models narrows the channel but never the box's own files.
	write(t, local, map[string]string{"models/own.toml": "[[serve]]\nname = \"own\"\nengine = \"vulkan\"\ncommand = \"srv\"\n"})
	if got := names(load(t, channel, local)); got != "alpha,own" {
		t.Errorf("local model dropped by models: %s", got)
	}

	write(t, local, map[string]string{"gabija.toml": pinned + "models = [\"beta\", \"gone\"]\ndefault_model = \"beta\"\nauth = false\n"})
	c := load(t, channel, local)
	if c.Settings.DefaultModel != "beta" || c.Settings.Auth {
		t.Errorf("local settings did not win: %+v", c.Settings)
	}
	if c.Settings.HealthTimeout != 300 {
		t.Errorf("an unset key lost its default: %d", c.Settings.HealthTimeout)
	}
	if strings.Contains(c.Render(""), "apiKeys") {
		t.Error("auth off must omit apiKeys")
	}
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "gone") {
		t.Errorf("a models entry the channel lacks should warn: %q", c.Warnings)
	}
}

func TestRefused(t *testing.T) {
	serve := func(extra string) string {
		return "[[serve]]\nname = \"x\"\nengine = \"vulkan\"\ncommand = \"srv\"\n" + extra
	}
	cases := map[string]map[string]string{
		"fetch directory outside the models dir": {"models/bad.toml": "[[fetch]]\ndir = \"../escape\"\nrepo = \"example/x\"\n"},
		"absolute fetch directory":               {"models/bad.toml": "[[fetch]]\ndir = \"/abs\"\nrepo = \"example/x\"\n"},
		"fetch without a repo":                   {"models/bad.toml": "[[fetch]]\ndir = \"x\"\n"},
		"unknown serve key":                      {"models/bad.toml": serve("bogus = 1\n")},
		"negative ttl":                           {"models/bad.toml": serve("ttl = -1\n")},
		"command of only comments":               {"models/bad.toml": "[[serve]]\nname = \"x\"\nengine = \"vulkan\"\ncommand = \"# nothing\"\n"},
		"context macro without a context":        {"models/bad.toml": "[[serve]]\nname = \"x\"\nengine = \"vulkan\"\ncommand = \"srv -c ${CONTEXT}\"\n"},
		"bad model name":                         {"models/bad.toml": "[[serve]]\nname = \"a b\"\nengine = \"vulkan\"\ncommand = \"srv\"\n"},
		"unknown setting":                        {"gabija.toml": "defualt_model = \"alpha\"\n"},
		"models directory at the root":           {"gabija.toml": "models_dir = \"/models\"\n"},
		"relative models directory":              {"gabija.toml": "models_dir = \"models/here\"\n"},
		"bad service user":                       {"gabija.toml": "service_user = \"Bad User\"\n"},
		"boot argument that is a command":        {"gabija.toml": "boot_params = [\"a=1\\\" ; touch /x ; \\\"\"]\n"},
		"boot argument grub would expand":        {"gabija.toml": "boot_params = [\"a=$(id)\"]\n"},
		"listening with no port":                 {"gabija.toml": "listen = \"0.0.0.0:\"\n"},
		"engine without an image":                {"engines.toml": "[vulkan]\npodman = [\"-x\"]\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			channel, local := fixture(t)
			write(t, local, files)
			if _, err := Load(Options{ChannelDir: channel, LocalDir: local}); err == nil {
				t.Error("loaded, but should have been refused")
			}
		})
	}

	t.Run("channel naming another channel", func(t *testing.T) {
		channel, local := fixture(t)
		write(t, channel, map[string]string{"channel.toml": "default_model = \"alpha\"\nchannel = \"/elsewhere\"\n"})
		if _, err := Load(Options{ChannelDir: channel, LocalDir: local}); err == nil {
			t.Error("loaded, but should have been refused")
		}
	})
}

func TestChannelFromLocalSetting(t *testing.T) {
	channel, local := fixture(t)
	write(t, local, map[string]string{"gabija.toml": pinned + "channel = \"" + channel + "\"\n"})
	c, err := Load(Options{Builtin: gabija.Channel(), LocalDir: local})
	if err != nil {
		t.Fatal(err)
	}
	if c.ChannelSource != channel || names(c) != "alpha,beta" {
		t.Errorf("box's channel setting ignored: %s %s", c.ChannelSource, names(c))
	}
}

// A release is pinned with its hash, as an image is with its digest. A tag a
// box names of its own leaves the channel's hash behind with the channel's
// tag, and a channel must pin what it names.
func TestReleasesArePinned(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	load := func(channelSays, boxSays string) (*Catalog, error) {
		t.Helper()
		channel, local := fixture(t)
		write(t, channel, map[string]string{"channel.toml": "default_model = \"alpha\"\n" + channelSays})
		write(t, local, map[string]string{"gabija.toml": pinned + boxSays})
		return Load(Options{ChannelDir: channel, LocalDir: local})
	}
	channelPins := "llama_swap_version = \"v233@sha256:" + a + "\"\nfintan_version = \"v1.2.3@sha256:" + a + "\"\n"
	for name, tc := range map[string]struct {
		channel, box                     string
		swap, swapSum, fintan, fintanSum string
	}{
		"the channel's":        {channelPins, "", "v233", a, "v1.2.3", a},
		"the box's own tags":   {channelPins, "llama_swap_version = \"v240\"\nfintan_version = \"v1.3.0\"\n", "v240", "", "v1.3.0", ""},
		"the box's own pins":   {channelPins, "llama_swap_version = \"v240@sha256:" + b + "\"\n", "v240", b, "v1.2.3", a},
		"the newest":           {"llama_swap_version = \"latest\"\n", "", "latest", "", "", ""},
		"nothing named at all": {"", "", "latest", "", "", ""},
	} {
		c, err := load(tc.channel, tc.box)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		s := c.Settings
		if s.LlamaSwapVersion != tc.swap || s.LlamaSwapSHA256 != tc.swapSum || s.FintanVersion != tc.fintan || s.FintanSHA256 != tc.fintanSum {
			t.Errorf("%s: llama-swap %q %q, fintan %q %q", name, s.LlamaSwapVersion, s.LlamaSwapSHA256, s.FintanVersion, s.FintanSHA256)
		}
	}
	for name, tc := range map[string]struct{ channel, box, want string }{
		"a channel's bare llama-swap tag": {"llama_swap_version = \"v233\"\n", "", "names no archive"},
		"a channel's bare fintan tag":     {"fintan_version = \"v1.2.3\"\n", "", "names no archive"},
		"the newest, pinned":              {"", "llama_swap_version = \"latest@sha256:" + a + "\"\n", "cannot be pinned"},
		"a short hash":                    {"", "llama_swap_version = \"v233@sha256:abc\"\n", "release tag"},
		"a hash in capitals":              {"", "fintan_version = \"v1.2.3@sha256:" + strings.ToUpper(a) + "\"\n", "release tag"},
		"a path for a tag":                {"", "llama_swap_version = \"v233/../x\"\n", "release tag"},
	} {
		if _, err := load(tc.channel, tc.box); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one saying %q", name, err, tc.want)
		}
	}
}

// A marker written by the original shell implementation must still be
// recognised, or a box would re-verify every download on its first run.
func TestFetchMarker(t *testing.T) {
	f := Fetch{Dir: "alpha", Repo: "example/alpha-GGUF", Files: []string{"*.gguf"}}
	if got := f.Marker(); got != ".gabija-fetch-c65209f9c1f8" {
		t.Errorf("marker = %s", got)
	}
	pinned := f
	pinned.Revision = "abc"
	if pinned.Marker() == f.Marker() {
		t.Error("a changed revision must change the marker")
	}
}

// The shipped channel and example must themselves load.
func TestShipped(t *testing.T) {
	c, err := Load(Options{Builtin: gabija.Channel(), LocalDir: filepath.Join(t.TempDir(), "absent")})
	if err != nil {
		t.Fatalf("built-in channel: %v", err)
	}
	if c.Serve(c.Settings.DefaultModel) == nil {
		t.Error("built-in channel has no default model")
	}
	for _, s := range c.Serves {
		if s.Context == 0 {
			t.Errorf("%s: channel models declare their context size", s.Name)
		}
	}
	if len(c.Warnings) != 0 {
		t.Errorf("built-in channel warns: %q", c.Warnings)
	}
	if c.Settings.LlamaSwapSHA256 == "" {
		t.Error("built-in channel does not pin llama-swap to an archive")
	}
	if _, err := Load(Options{Builtin: gabija.Channel(), LocalDir: "../../local.example"}); err != nil {
		t.Fatalf("local.example: %v", err)
	}
}

// The example says that every setting above its tables is shown as the box
// already has it. Uncommented, each must leave the box exactly as the
// channel alone does.
func TestTheExampleShowsWhatABoxDoesWithoutIt(t *testing.T) {
	raw, err := os.ReadFile("../../local.example/gabija.toml")
	if err != nil {
		t.Fatal(err)
	}
	settings, _, found := strings.Cut(string(raw), "\n# --- Tables")
	if !found {
		t.Fatal("the example no longer marks where its tables begin")
	}
	set := regexp.MustCompile(`(?m)^#([a-z_]+ = .*)$`)
	lines := set.FindAllStringSubmatch(settings, -1)
	if len(lines) < 20 {
		t.Fatalf("found only %d settings in the example", len(lines))
	}
	plain, err := Load(Options{Builtin: gabija.Channel(), LocalDir: filepath.Join(t.TempDir(), "absent")})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		local := t.TempDir()
		write(t, local, map[string]string{"gabija.toml": line[1] + "\n"})
		c, err := Load(Options{Builtin: gabija.Channel(), LocalDir: local})
		if err != nil {
			t.Errorf("%s: %v", line[1], err)
			continue
		}
		// As printed, so that a list set to nothing is the list left out.
		if fmt.Sprintf("%+v", c.Settings) != fmt.Sprintf("%+v", plain.Settings) || c.Paths != plain.Paths ||
			names(c) != names(plain) || len(c.Warnings) != 0 {
			t.Errorf("uncommenting %q changes the box (warnings: %q)", line[1], c.Warnings)
		}
	}
}

// What a box said about something an update took away is set aside with a
// warning. No command, the next update's included, runs on a box whose
// files do not load.
func TestWhatTheChannelDroppedDoesNotStopTheBox(t *testing.T) {
	for name, tc := range map[string]struct {
		files       map[string]string
		serves, def string
		warning     string
	}{
		"an adjusted model": {
			files:  map[string]string{"models/mine.toml": "[[serve]]\nname = \"gone\"\ncontext = 4096\n"},
			serves: "alpha,beta", def: "alpha", warning: `adjusts "gone"`,
		},
		"the engine of the box's own model": {
			files:  map[string]string{"models/mine.toml": "[[serve]]\nname = \"x\"\nengine = \"gone\"\ncommand = \"srv\"\n"},
			serves: "alpha,beta", def: "alpha", warning: `engine "gone"`,
		},
		"the default the box chose": {
			files:  map[string]string{"gabija.toml": pinned + "default_model = \"gone\"\n"},
			serves: "alpha,beta", def: "alpha", warning: `default_model is "gone"`,
		},
		"a default the box did not enable": {
			files:  map[string]string{"gabija.toml": pinned + "models = [\"beta\"]\n"},
			serves: "beta", def: "beta", warning: `default_model is "alpha"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			channel, local := fixture(t)
			write(t, local, tc.files)
			c := load(t, channel, local)
			if names(c) != tc.serves || c.Settings.DefaultModel != tc.def {
				t.Errorf("serves %s, default %s", names(c), c.Settings.DefaultModel)
			}
			if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], tc.warning) {
				t.Errorf("warnings = %q", c.Warnings)
			}
		})
	}
	// The channel's own files are held to it.
	channel, local := fixture(t)
	write(t, channel, map[string]string{"models/bad.toml": "[[serve]]\nname = \"x\"\nengine = \"nosuch\"\ncommand = \"srv\"\n"})
	if _, err := Load(Options{ChannelDir: channel, LocalDir: local}); err == nil {
		t.Error("a channel whose model has no engine loaded")
	}
}

func TestAnOptionalModelIsOnTheBoxesThatAskForIt(t *testing.T) {
	channel, local := fixture(t)
	write(t, channel, map[string]string{"models/extra.toml": `optional = true
[[fetch]]
dir  = "extra"
repo = "example/extra"
[[serve]]
name    = "extra-model"
engine  = "vulkan"
command = "srv"
`})
	c := load(t, channel, local)
	if names(c) != "alpha,beta" || len(c.Fetches) != 1 || len(c.Warnings) != 0 {
		t.Errorf("serves %s, %d downloads, warnings %q", names(c), len(c.Fetches), c.Warnings)
	}
	for _, how := range []string{"extra_models = [\"extra\"]\n", "models = [\"alpha\", \"beta\", \"extra\"]\n"} {
		write(t, local, map[string]string{"gabija.toml": pinned + how})
		if c := load(t, channel, local); names(c) != "alpha,beta,extra-model" || len(c.Fetches) != 2 || len(c.Warnings) != 0 {
			t.Errorf("%s: serves %s, warnings %q", how, names(c), c.Warnings)
		}
	}
	// A box that speaks of it without having it is told how to.
	write(t, local, map[string]string{
		"gabija.toml":      pinned + "default_model = \"extra-model\"\n",
		"models/mine.toml": "[[serve]]\nname = \"extra-model\"\nttl = 5\n",
	})
	c = load(t, channel, local)
	if len(c.Warnings) != 2 || !strings.Contains(c.Warnings[0], "extra_models") || !strings.Contains(c.Warnings[1], "extra_models") || c.Settings.DefaultModel != "alpha" {
		t.Errorf("default %s, warnings %q", c.Settings.DefaultModel, c.Warnings)
	}
}

func TestTheModelServerIsFoundWhereItListens(t *testing.T) {
	for listen, want := range map[string]string{
		"0.0.0.0:8080":      "http://127.0.0.1:8080/v1",
		":8080":             "http://127.0.0.1:8080/v1",
		"[::]:8080":         "http://127.0.0.1:8080/v1",
		"127.0.0.1:9000":    "http://127.0.0.1:9000/v1",
		"localhost:9000":    "http://localhost:9000/v1",
		"192.0.2.7:8080":    "http://192.0.2.7:8080/v1",
		"[2001:db8::1]:808": "http://[2001:db8::1]:808/v1",
	} {
		s := Settings{Listen: listen}
		if got := s.LocalEndpoint(); got != want {
			t.Errorf("listening on %s: %s, want %s", listen, got, want)
		}
	}
}
