// SPDX-License-Identifier: AGPL-3.0-or-later

// gabija tends a local-LLM stack on an AMD Strix Halo box (Debian).
// See README.md for use.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/TaraTheStar/gabija"
	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/host"
	"github.com/TaraTheStar/gabija/internal/release"
	"github.com/TaraTheStar/gabija/internal/stack"
	"github.com/TaraTheStar/gabija/internal/sys"
	"github.com/TaraTheStar/gabija/internal/ui"
)

// version is set at build time; a plain 'go build' leaves it as "dev".
var version = "dev"

type options struct {
	yes        bool
	localDir   string
	channelDir string
	pull       bool
	refetch    bool
	startOver  bool
}

func main() {
	err := root().Execute()
	if err == nil {
		return
	}
	// A command run on the person's behalf ('gabija shell') reports its own
	// failure; pass its exit status through instead of adding to it.
	var exit stack.ExitStatus
	if errors.As(err, &exit) {
		os.Exit(int(exit))
	}
	fmt.Fprintf(os.Stderr, "\n!! %v\n", err)
	os.Exit(1)
}

func root() *cobra.Command {
	o := &options{}
	cmd := &cobra.Command{
		Use:           "gabija",
		Short:         "Tends a local-LLM stack on an AMD Strix Halo box",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.CompletionOptions.DisableDefaultCmd = true
	pf := cmd.PersistentFlags()
	pf.BoolVarP(&o.yes, "yes", "y", false, "answer yes to every prompt")
	pf.StringVar(&o.localDir, "local", "/etc/gabija", "this box's own settings, engines and models")
	pf.StringVar(&o.channelDir, "channel", "", "use a channel directory in place of the built-in one")

	applyFlags := func(c *cobra.Command) *cobra.Command {
		c.Flags().BoolVar(&o.pull, "pull", false, "re-pull engine images even if present, to pick up a new build behind a rolling tag")
		c.Flags().BoolVar(&o.refetch, "refetch", false, "re-run every model download to verify files")
		c.Flags().BoolVar(&o.startOver, "start-over", false, "when fintan's address changes and it has people, set its data aside and begin again")
		return c
	}

	cmd.AddCommand(
		applyFlags(&cobra.Command{
			Use:   "setup",
			Short: "Prepare a fresh box, then apply. Safe to re-run; stops once if a reboot is needed",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				s, err := o.privileged()
				if err != nil {
					return err
				}
				if err := host.Setup(s.UI, s.Cat, version); err != nil {
					if errors.Is(err, host.ErrRebootNeeded) {
						return nil
					}
					return err
				}
				s.AskFirst = true
				return s.Apply()
			},
		}),
		applyFlags(&cobra.Command{
			Use:   "apply",
			Short: "Make the box match the channel plus its own overrides",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				return o.apply()
			},
		}),
		applyFlags(&cobra.Command{
			Use:   "update",
			Short: "Install the latest gabija release, then apply",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				if err := becomeRoot(); err != nil {
					return err
				}
				// The gabija the box uses is the one to bring up to date.
				// Updating a copy left in a download directory would leave
				// the plain command as it was, applying what it always did.
				if host.InstalledApart() {
					fmt.Printf("\n    This is a copy of gabija. The one this box uses is %s, so that one does the updating.\n", host.SelfPath)
					return syscall.Exec(host.SelfPath, append([]string{"gabija", "update"}, o.forwarded()...), os.Environ())
				}
				path, updated, err := stack.SelfUpdate(ui.New(o.yes), release.NewClient(), version)
				if err != nil {
					return err
				}
				if !updated {
					return o.apply()
				}
				// Hand over, so the new release does the applying with
				// the channel it carries.
				return syscall.Exec(path, append([]string{"gabija", "apply"}, o.forwarded()...), os.Environ())
			},
		}),
		&cobra.Command{
			Use:   "status",
			Short: "Show what is declared, what is on disk, and what is running",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				s, err := o.privileged()
				if err != nil {
					return err
				}
				if err := s.Status(version); err != nil {
					return err
				}
				unprepared(s)
				return nil
			},
		},
		&cobra.Command{
			Use:   "prune",
			Short: "Remove model directories and engine images nothing uses",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				s, err := o.privileged()
				if err != nil {
					return err
				}
				return s.Prune()
			},
		},
		&cobra.Command{
			Use:   "key",
			Short: "Print the API key clients must send",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				s, err := o.privileged()
				if err != nil {
					return err
				}
				key, err := s.Key()
				if err != nil {
					return err
				}
				fmt.Println(key)
				return nil
			},
		},
		&cobra.Command{
			Use:       "logs [fintan|containers]",
			Short:     "Follow the llama-swap log, fintan's, or that of what starts its containers",
			Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
			ValidArgs: []string{"fintan", "containers"},
			RunE: func(_ *cobra.Command, args []string) error {
				if err := becomeRoot(); err != nil {
					return err
				}
				switch {
				case len(args) == 0:
					return stack.Logs()
				case args[0] == "containers":
					return stack.ContainersLogs()
				}
				return stack.FintanLogs()
			},
		},
		&cobra.Command{
			Use:   "setup-link",
			Short: "Print the link by which fintan's first person joins",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				s, err := o.privileged()
				if err != nil {
					return err
				}
				fmt.Fprintln(s.UI.Out)
				return s.SetupLink()
			},
		},
		clientCommand(o),
		shellCommand(o),
		&cobra.Command{
			Use:       "render [fintan]",
			Short:     "Print the llama-swap config that apply would install, or fintan's, changing nothing",
			Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
			ValidArgs: []string{"fintan"},
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := o.load()
				if err != nil {
					return err
				}
				for _, w := range c.Warnings {
					fmt.Fprintf(os.Stderr, "!! %s\n", w)
				}
				if len(args) == 1 {
					settings, err := c.FintanSettings()
					if err != nil {
						return err
					}
					cfg, err := catalog.RenderFintan(settings)
					if err != nil {
						return err
					}
					fmt.Print(cfg)
					return nil
				}
				key := ""
				if c.Settings.Auth {
					key = "<api key>"
				}
				fmt.Print(c.Render(key))
				return nil
			},
		},
	)
	return cmd
}

func clientCommand(o *options) *cobra.Command {
	client := &cobra.Command{
		Use:   "client",
		Short: "Print a ready-made config for a program on another machine",
	}
	client.AddCommand(&cobra.Command{
		Use:   "enso",
		Short: "Print an ensō config that uses this box as its model server",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			s, err := o.privileged()
			if err != nil {
				return err
			}
			// The config is the only thing on stdout, so it can be
			// redirected straight into a file.
			s.UI.Out = os.Stderr
			cfg, err := s.ClientEnso()
			if err != nil {
				return err
			}
			fmt.Print(cfg)
			return nil
		},
	})
	return client
}

func shellCommand(o *options) *cobra.Command {
	c := &cobra.Command{
		Use:   "shell ENGINE [COMMAND...]",
		Short: "Run a throwaway container of an engine with the GPU and models attached",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			s, err := o.privileged()
			if err != nil {
				return err
			}
			return s.Shell(args[0], args[1:])
		},
	}
	// Everything after the engine name belongs to the container, flags
	// included.
	c.Flags().SetInterspersed(false)
	return c
}

func (o *options) load() (*catalog.Catalog, error) {
	return catalog.Load(catalog.Options{
		Builtin:    gabija.Channel(),
		LocalDir:   o.localDir,
		ChannelDir: o.channelDir,
	})
}

// privileged is the start of every command that reads or changes the box.
func (o *options) privileged() (*stack.Stack, error) {
	if err := becomeRoot(); err != nil {
		return nil, err
	}
	c, err := o.load()
	if err != nil {
		return nil, err
	}
	// On stderr, since 'key' and 'client' are read by other programs.
	for _, w := range c.Warnings {
		fmt.Fprintf(os.Stderr, "    !! %s\n", w)
	}
	return &stack.Stack{UI: ui.New(o.yes), Cat: c, Release: release.NewClient(), Pull: o.pull, Refetch: o.refetch, StartOver: o.startOver}, nil
}

// apply makes the box match what is declared, and says when the host
// itself is owed something that only setup does.
func (o *options) apply() error {
	s, err := o.privileged()
	if err != nil {
		return err
	}
	if err := host.OlderThanInstalled(version); err != nil {
		return err
	}
	if err := s.Apply(); err != nil {
		return err
	}
	unprepared(s)
	return nil
}

func unprepared(s *stack.Stack) {
	owed := host.Unprepared(s.Cat)
	if len(owed) == 0 {
		return
	}
	s.UI.Say("This box needs 'gabija setup' run again")
	for _, o := range owed {
		s.UI.Warn("%s", o)
	}
	fmt.Fprintln(s.UI.Out)
}

// forwarded are the options to repeat when handing over to another gabija.
func (o *options) forwarded() []string {
	args := []string{"--local", o.localDir}
	if o.channelDir != "" {
		args = append(args, "--channel", o.channelDir)
	}
	if o.yes {
		args = append(args, "--yes")
	}
	if o.pull {
		args = append(args, "--pull")
	}
	if o.refetch {
		args = append(args, "--refetch")
	}
	if o.startOver {
		args = append(args, "--start-over")
	}
	return args
}

// becomeRoot re-runs gabija through sudo when it was started without
// privilege. gabija does its privileged work directly and drops to the
// service account for everything that account owns, so it needs to start as
// root; asking through sudo keeps that a visible, per-run decision.
func becomeRoot() error {
	if os.Geteuid() == 0 {
		sys.FullPath()
		return nil
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		// A Debian install that was given a root password leaves the
		// first user out of the sudo group, and may not install sudo at
		// all.
		return errors.New("this needs root, and sudo is not installed. As root: apt install sudo && usermod -aG sudo <you>, then log in again")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// sudo keeps the working directory but not always PATH, so name
	// directories by their full path.
	args := []string{"sudo", "--", exe}
	rest := os.Args[1:]
	for i, a := range rest {
		if (a == "--local" || a == "--channel") && i+1 < len(rest) {
			if abs, err := filepath.Abs(rest[i+1]); err == nil {
				rest[i+1] = abs
			}
		}
	}
	return syscall.Exec(sudo, append(args, rest...), os.Environ())
}
