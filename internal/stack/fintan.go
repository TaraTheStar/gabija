// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/release"
	"github.com/TaraTheStar/gabija/internal/sys"
)

// fintan is the household's assistant. gabija installs it and writes its
// configuration; fintan itself knows nothing of gabija and would run the
// same from that file with gabija gone.

const (
	fintanUnit = "fintan.service"
	fintanRepo = "TaraTheStar/fintan"
	// How many copies of fintan's data from before an upgrade to keep.
	keepBackups = 3
	// startedOver marks the copy made when fintan begins again. It is the
	// only one there is of what those people said, so nothing rotates it.
	startedOver = "start-over"
)

func (s *Stack) fintanStamp() string { return filepath.Join(s.Cat.Paths.StateDir, "fintan.version") }

// fintanOriginStamp records the address fintan last came up at. People's
// passkeys are tied to that address, so it is what a change is measured
// against, and not whatever a failed attempt left in the configuration.
func (s *Stack) fintanOriginStamp() string {
	return filepath.Join(s.Cat.Paths.StateDir, "fintan.origin")
}

// servedOrigin is the address fintan's people joined at, or "" on a box
// where fintan has not run.
func (s *Stack) servedOrigin() string {
	if raw, err := os.ReadFile(s.fintanOriginStamp()); err == nil {
		return strings.TrimSpace(string(raw))
	}
	// A box set up before the address was recorded: what it runs with now
	// is what it came up at.
	raw, err := os.ReadFile(catalog.FintanConfigFile)
	if err != nil {
		return ""
	}
	var cfg map[string]any
	if toml.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	return catalog.FintanOrigin(cfg)
}

func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return origin
	}
	return u.Hostname()
}

// errHasPeople is in what fintan says when asked for a setup link on a box
// somebody has already joined.
const errHasPeople = "already has people"

// guardMove settles, before anything is changed, whether fintan may go to
// the address it is about to be given. Getting a certificate for the new
// name replaces the old name's, so by then it is too late to refuse.
func (s *Stack) guardMove() error {
	if !s.Cat.Settings.RunsFintan() {
		return nil
	}
	settings, err := s.Cat.FintanSettings()
	if err != nil {
		return err
	}
	rendered, err := catalog.RenderFintan(settings)
	if err != nil {
		return err
	}
	acct, err := s.fintanAccount(false)
	if err != nil {
		// No account yet, so nobody in it to lock out. One that is not
		// gabija's is refused where fintan is installed.
		return nil
	}
	s.startOver, err = s.guardOrigin(acct, rendered, catalog.FintanOrigin(settings), catalog.FintanDataDir(settings))
	return err
}

// guardOrigin stops a change of address from quietly locking everybody
// out. A passkey works at the address it was made for and nowhere else,
// and fintan makes no new setup link once it has people, so moving a box
// with people in it leaves nobody able to sign in, the operator included.
// It reports whether fintan's data is to be set aside and begun again.
func (s *Stack) guardOrigin(acct *sys.Account, rendered, origin, data string) (startOver bool, err error) {
	was := s.servedOrigin()
	// A passkey is tied to the name and not the port, so a change of port
	// alone locks nobody out.
	if was == "" || originHost(was) == originHost(origin) || !acct.Exists(data) {
		return false, nil
	}
	if _, err := os.Stat(catalog.FintanBin); err != nil {
		return false, nil
	}
	// Ask fintan itself, with the configuration it is about to get: it
	// refuses a setup link exactly when somebody has joined.
	probe := filepath.Join(filepath.Dir(catalog.FintanConfigFile), ".fintan.toml.asking")
	if err := sys.ReplaceFile(probe, []byte(rendered), 0o644); err != nil {
		return false, err
	}
	defer os.Remove(probe)
	_, err = acct.Output(catalog.FintanBin, "setup-link", "-config", probe)
	if err == nil {
		return false, nil
	}
	if !strings.Contains(err.Error(), errHasPeople) {
		return false, fmt.Errorf("fintan's address is changing from %s to %s, and fintan would not say whether anybody has joined: %w", was, origin, err)
	}
	if !s.StartOver {
		return false, fmt.Errorf(`fintan has people who joined at %s, and it is being moved to %s.
    Their passkeys work at the old address only, and fintan gives no new
    setup link to a box that has people, so after the move nobody could
    sign in. Nothing has been changed.
    To move it and begin again with nobody in it, run:
        gabija apply --start-over
    That keeps a copy of everything fintan holds in %s first.
    To stay at %s, put the settings back as they were`, was, origin, catalog.FintanBackups, was)
	}
	return true, nil
}

// checkFintanConfig asks the fintan that is about to run whether it would
// start with the configuration about to be written, before either replaces
// what works. fintan refuses a setting it does not know, so otherwise a
// mismatch shows only after the working configuration is gone and fintan
// has stopped. binary is a fintan not yet installed, which is tried from
// beside bin; with none, bin itself is asked. The configuration is tried
// from a file of its own in confDir.
func checkFintanConfig(run func(string, ...string) (string, error), bin string, binary []byte, confDir, rendered string) error {
	if binary != nil {
		probe := filepath.Join(filepath.Dir(bin), ".fintan.checking")
		if err := sys.ReplaceFile(probe, binary, 0o755); err != nil {
			return err
		}
		defer os.Remove(probe)
		bin = probe
	}
	conf := filepath.Join(confDir, ".fintan.toml.checking")
	if err := sys.ReplaceFile(conf, []byte(rendered), 0o644); err != nil {
		return err
	}
	defer os.Remove(conf)
	if _, err := run(bin, "check-config", "-config", conf); err != nil {
		return fmt.Errorf(`fintan would not start with the configuration gabija would give it, so
    neither fintan nor its configuration has been changed: %w`, err)
	}
	return nil
}

func (s *Stack) installedFintan() string {
	raw, _ := os.ReadFile(s.fintanStamp())
	return strings.TrimSpace(string(raw))
}

// fileVersion names a binary on disk by what is in it, so replacing the
// file is what brings on an upgrade.
func fileVersion(content []byte) string {
	sum := sha256.Sum256(content)
	return fmt.Sprintf("file-%x", sum[:6])
}

// wantedFintan names the fintan this box asks for. A build on disk wins over
// the release and is read here; a release is not fetched until it is needed.
func (s *Stack) wantedFintan() (version string, binary []byte, err error) {
	set := s.Cat.Settings
	if set.FintanBinary == "" {
		return set.FintanVersion, nil, nil
	}
	if binary, err = os.ReadFile(set.FintanBinary); err != nil {
		return "", nil, fmt.Errorf("fintan_binary: %w", err)
	}
	return fileVersion(binary), binary, nil
}

// keepsNewerFintan reports whether the fintan in place is a newer release
// than the one this gabija goes with, and so stays. A fintan that has
// started once may have changed how its data is stored, which an older one
// cannot read back. A build the box names is put in place whatever was
// there: whoever names one has chosen it.
func (s *Stack) keepsNewerFintan(want, have string) bool {
	return s.Cat.Settings.FintanBinary == "" && release.Older(want, have)
}

// fintanAccount is the account fintan runs under, created when missing. It
// is fintan's own for the reason the model server has one: fintan holds
// everything its people have said, the model server holds a key, and
// neither is the other's to read. Nothing logs in as it.
func (s *Stack) fintanAccount(create bool) (*sys.Account, error) {
	name := s.Cat.Settings.FintanUser
	acct, err := sys.LookupAccount(name)
	if errors.Is(err, sys.ErrNoAccount) && create {
		if err := sys.Run("useradd", "--system", "--create-home", "--home-dir", catalog.FintanHome,
			"--shell", "/usr/sbin/nologin", name); err != nil {
			return nil, err
		}
		s.UI.OK("Created the account '%s'", name)
		acct, err = sys.LookupAccount(name)
	}
	if err != nil {
		return nil, err
	}
	// Everything gabija does for fintan is under this one directory, so an
	// account of the same name that lives elsewhere is somebody else's.
	if acct.Home != catalog.FintanHome {
		return nil, fmt.Errorf("the account '%s' exists with its home at %s, so it is not the one gabija makes for fintan. Set fintan_user in /etc/gabija/gabija.toml to another name", name, acct.Home)
	}
	if create {
		if err := os.Chmod(acct.Home, 0o700); err != nil {
			return nil, err
		}
	}
	return acct, nil
}

// fintanPresent reports whether gabija installed fintan here and it has not
// been removed since.
func (s *Stack) fintanPresent() bool {
	_, err := os.Stat(catalog.FintanBin)
	return err == nil && s.installedFintan() != ""
}

func fintanActive() bool { return sys.Succeeds("systemctl", "is-active", "--quiet", fintanUnit) }

// applyFintan installs fintan, the channel's release or a build the box
// names, and keeps it pointed at this box's model server. A box that asks
// for none is left alone, and so is everything a fintan already there relies
// on.
func (s *Stack) applyFintan() (err error) {
	set := s.Cat.Settings
	u := s.UI
	if !set.RunsFintan() {
		if s.fintanPresent() {
			u.Say("fintan")
			u.OK("No longer turned on in gabija.toml: left as it is, with what it uses")
		}
		return nil
	}
	u.Say("fintan")

	settings, err := s.Cat.FintanSettings()
	if err != nil {
		return err
	}
	rendered, err := catalog.RenderFintan(settings)
	if err != nil {
		return err
	}
	want, binary, err := s.wantedFintan()
	if err != nil {
		return err
	}
	have := s.installedFintan()
	_, missing := os.Stat(catalog.FintanBin)
	newer := missing == nil && s.keepsNewerFintan(want, have)
	install := (missing != nil || want != have) && !newer
	acct, err := s.fintanAccount(true)
	if err != nil {
		return err
	}
	data := catalog.FintanDataDir(settings)
	// Both fintan and what starts its containers run on the same binary
	// and configuration.
	restart, restartContainers := s.owedBy("fintan"), s.owedBy("fintan-containers")
	owe := func() error { return errors.Join(restart.mark(), restartContainers.mark()) }

	// What can fail for want of a network comes before fintan is stopped.
	if install && binary == nil {
		if err := needGitHub(); err != nil {
			return err
		}
		if binary, _, err = fetchRelease(s.Release, fintanRepo, want, set.FintanSHA256, "fintan"); err != nil {
			return err
		}
	}
	if err := s.pullContainersImage(settings); err != nil {
		return err
	}
	next := binary
	if !install {
		next = nil
	}
	if err := checkFintanConfig(acct.Output, catalog.FintanBin, next, filepath.Dir(catalog.FintanConfigFile), rendered); err != nil {
		return err
	}

	// A stop that came to nothing is undone: until something of fintan's
	// has been changed, the one that was running can simply go on.
	stopped, changed := false, false
	stop := func() error {
		if stopped || !fintanActive() {
			return nil
		}
		stopped = true
		return sys.Run("systemctl", "stop", fintanUnit)
	}
	defer func() {
		if err == nil || !stopped || changed {
			return
		}
		if sys.Succeeds("systemctl", "start", fintanUnit) {
			u.Warn("fintan was stopped for this and has been started again as it was")
		}
	}()

	origin := catalog.FintanOrigin(settings)
	if s.startOver {
		if err := stop(); err != nil {
			return err
		}
		if err := s.backupFintan(acct, data, startedOver); err != nil {
			return err
		}
		changed = true
		if err := acct.Run("rm", "-rf", "--", data); err != nil {
			return err
		}
		u.OK("Set fintan's data aside to begin again at %s", origin)
	}

	if install {
		// A new fintan may change how its data is stored when it starts,
		// and that cannot be undone. So the old one is stopped and a copy
		// of everything it holds is kept first.
		if acct.Exists(data) {
			if err := stop(); err != nil {
				return err
			}
			label := have
			if label == "" {
				label = "before-gabija"
			}
			if err := s.backupFintan(acct, data, label); err != nil {
				return err
			}
		}
		if err := owe(); err != nil {
			return err
		}
		if err := sys.ReplaceFile(catalog.FintanBin, binary, 0o755); err != nil {
			return err
		}
		changed = true
		if err := sys.ReplaceFile(s.fintanStamp(), []byte(want+"\n"), 0o644); err != nil {
			return err
		}
		if have != "" {
			u.OK("Installed %s (was %s)", want, have)
		} else {
			u.OK("Installed %s", want)
		}
	} else if newer {
		u.Warn("Installed: %s, which is newer than the %s this gabija goes with, so it is left in place", have, want)
		u.Line("'gabija update' brings the gabija that goes with it.")
	} else {
		u.OK("Installed: %s", have)
	}

	// The unit lets fintan write here and nowhere else, so it has to exist
	// before the first start.
	if err := acct.Run("mkdir", "-p", "-m", "0700", "--", data); err != nil {
		return err
	}

	key := ""
	if catalog.FintanUsesLocalKey(settings) {
		key = s.readKey()
	}
	if key != "" {
		wrote, err := acct.WriteFileIfChanged(catalog.FintanKeyFile, []byte(key+"\n"), 0o600)
		if err != nil {
			return err
		}
		if wrote {
			if err := restart.mark(); err != nil {
				return err
			}
		}
	} else if err := acct.Run("rm", "-f", "--", catalog.FintanKeyFile); err != nil {
		return err
	}

	cfg := catalog.FintanConfigFile
	old, err := os.ReadFile(cfg)
	if err != nil || !bytes.Equal(old, []byte(rendered)) {
		// A configuration from before gabija managed fintan here was
		// written by hand; keep one copy.
		if err == nil && !bytes.HasPrefix(old, []byte(catalog.GeneratedHeader)) {
			if _, serr := os.Stat(cfg + ".pre-gabija"); serr != nil {
				if err := sys.ReplaceFile(cfg+".pre-gabija", old, 0o644); err != nil {
					return err
				}
				u.Warn("Existing hand-written configuration saved as %s.pre-gabija", cfg)
			}
		}
		if err := owe(); err != nil {
			return err
		}
		if err := sys.ReplaceFile(cfg, []byte(rendered), 0o644); err != nil {
			return err
		}
		u.OK("Updated %s", cfg)
	}

	unit := []byte(catalog.FintanUnit(acct.Name, settings))
	if old, err := os.ReadFile(catalog.FintanUnitFile); err != nil || !bytes.Equal(old, unit) {
		if err := restart.mark(); err != nil {
			return err
		}
		if err := sys.ReplaceFile(catalog.FintanUnitFile, unit, 0o644); err != nil {
			return err
		}
		u.OK("Updated the service unit")
	}
	if err := sys.Run("systemctl", "daemon-reload"); err != nil {
		return err
	}

	if err := s.applyContainers(restartContainers); err != nil {
		return err
	}

	if !sys.Succeeds("systemctl", "is-enabled", "--quiet", fintanUnit) {
		if _, err := sys.Output("systemctl", "enable", fintanUnit); err != nil {
			return err
		}
	}
	told := "Running; nothing changed"
	switch {
	case !fintanActive():
		if err := sys.Run("systemctl", "start", fintanUnit); err != nil {
			return err
		}
		told = "Started"
	case restart.is():
		// Cuts off any answer being written; the page reconnects.
		if err := sys.Run("systemctl", "restart", fintanUnit); err != nil {
			return err
		}
		told = "Restarted to pick up changes"
	}
	if err := restart.done(); err != nil {
		return err
	}
	// What checkFintanConfig cannot see, such as a certificate that does
	// not load, shows here, a moment after fintan starts.
	if staysUp(func() (string, bool) { return mainPID(sys.Output, fintanUnit), true }, aSecond) {
		u.OK("%s", told)
		return sys.ReplaceFile(s.fintanOriginStamp(), []byte(origin+"\n"), 0o644)
	}
	if log, err := sys.Output("journalctl", "-u", fintanUnit, "-n", "5", "--no-pager", "-o", "cat"); err == nil && log != "" {
		for _, line := range strings.Split(log, "\n") {
			u.Line("%s", line)
		}
	}
	return errors.New("fintan did not stay up. Its own words are above; the rest is in 'gabija logs fintan'")
}

// backupName sorts by time, so the oldest backups are the first names.
func backupName(now time.Time, version string) string {
	return fmt.Sprintf("%s-%s.tar.gz", now.UTC().Format("20060102T150405Z"), version)
}

// unfinished ends the name of a copy still being made.
const unfinished = ".part"

// staleBackups picks which copies to delete so that only the newest keep
// remain, with any that were cut off part way. One made when fintan began
// again is neither counted nor deleted.
func staleBackups(names []string, keep int) []string {
	var ours, stale []string
	for _, n := range names {
		switch {
		case strings.HasSuffix(n, ".tar.gz"+unfinished):
			stale = append(stale, n)
		case strings.HasSuffix(n, "-"+startedOver+".tar.gz"):
		case strings.HasSuffix(n, ".tar.gz"):
			ours = append(ours, n)
		}
	}
	sort.Strings(ours)
	if len(ours) > keep {
		stale = append(stale, ours[:len(ours)-keep]...)
	}
	return stale
}

// backupFintan copies fintan's data aside, as fintan's account: the copy
// holds what the data does and is as private.
func (s *Stack) backupFintan(acct *sys.Account, data, version string) error {
	dir := catalog.FintanBackups
	if err := acct.Run("mkdir", "-p", "-m", "0700", "--", dir); err != nil {
		return err
	}
	dest := filepath.Join(dir, backupName(time.Now(), version))
	// Under another name until it is whole, so that one cut off part way,
	// by a full disk above all, is never taken for a copy.
	part := dest + unfinished
	if err := acct.Run("tar", "-czf", part, "-C", filepath.Dir(data), "--", filepath.Base(data)); err != nil {
		acct.Succeeds("rm", "-f", "--", part)
		return fmt.Errorf("could not copy fintan's data aside: %w", err)
	}
	if err := acct.Run("mv", "--", part, dest); err != nil {
		return err
	}
	s.UI.OK("Copied fintan's data to %s", dest)

	listing, _ := acct.Output("ls", "-1", "--", dir)
	for _, old := range staleBackups(strings.Split(listing, "\n"), keepBackups) {
		if err := acct.Run("rm", "-f", "--", filepath.Join(dir, old)); err != nil {
			return err
		}
	}
	return nil
}

// linkIn finds the address in what 'fintan setup-link' prints.
func linkIn(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			return line
		}
	}
	return ""
}

// fintanSummary closes a run with how to reach fintan. Until somebody has
// joined, that is a link for the first person, who becomes its operator.
func (s *Stack) fintanSummary() {
	if !s.Cat.Settings.RunsFintan() {
		return
	}
	u := s.UI
	settings, err := s.Cat.FintanSettings()
	if err != nil {
		return
	}
	// A passkey made at this box's own address stops working the day the
	// box gets a name, so nobody is invited to make one in passing.
	if catalog.FintanIsLocal(settings) {
		u.Line("fintan is running, for this box only. People join once it has a name of")
		u.Line("its own: see [reach] in gabija.toml. To try it on this box before then,")
		u.Line("'gabija setup-link' gives a link.")
		fmt.Fprintln(u.Out)
		return
	}
	if err := s.SetupLink(); err != nil {
		u.Warn("%v", err)
	}
}

// SetupLink prints the link by which the first person joins fintan and
// becomes its operator. fintan mints it itself, against its own store, and
// refuses once anybody has joined.
func (s *Stack) SetupLink() error {
	if !s.Cat.Settings.RunsFintan() {
		return errors.New("fintan is not installed on this box (install_fintan is not set)")
	}
	u := s.UI
	settings, err := s.Cat.FintanSettings()
	if err != nil {
		return err
	}
	acct, err := s.fintanAccount(false)
	if err != nil {
		return err
	}
	origin := catalog.FintanOrigin(settings)
	local := catalog.FintanIsLocal(settings)
	tunnel := func() {
		if !local {
			return
		}
		_, port, _ := strings.Cut(strings.TrimPrefix(origin, "http://"), ":")
		u.Line("It serves this box only. To open it from another machine, run this there")
		u.Line("first and leave it running:")
		u.Line("    ssh -L %s:localhost:%s %s", port, port, ClientAddress(s.Cat))
	}

	out, err := acct.Output(catalog.FintanBin, "setup-link", "-config", catalog.FintanConfigFile)
	if err != nil {
		if !strings.Contains(err.Error(), errHasPeople) {
			return fmt.Errorf("could not get a setup link from fintan: %w", err)
		}
		u.Line("fintan is at %s. Its operator invites people from the page.", origin)
		tunnel()
		fmt.Fprintln(u.Out)
		return nil
	}
	link := linkIn(out)
	if link == "" {
		fmt.Fprintf(u.Out, "%s\n\n", out)
		return nil
	}
	u.Line("Nobody has joined fintan yet. Whoever opens this link becomes its first")
	u.Line("person and its operator. It works once:")
	fmt.Fprintf(u.Out, "\n        %s\n\n", link)
	u.Line("Asking again makes a new link and ends the one before.")
	tunnel()
	if local {
		u.Line("A passkey made here is tied to this address. When the box gets a name of")
		u.Line("its own, fintan begins again with nobody in it.")
	}
	fmt.Fprintln(u.Out)
	return nil
}

func (s *Stack) fintanStatus() {
	set := s.Cat.Settings
	have := s.installedFintan()
	if !set.RunsFintan() && have == "" {
		return
	}
	u := s.UI
	u.Say("fintan")
	if !set.RunsFintan() {
		u.Warn("Installed (%s) but no longer turned on in gabija.toml; gabija leaves it as it is", have)
		return
	}
	if have == "" {
		u.Warn("Not installed (install it with 'gabija apply')")
		return
	}
	settings, err := s.Cat.FintanSettings()
	if err != nil {
		u.Warn("%v", err)
		return
	}
	if fintanActive() {
		u.OK("fintan is running at %s", catalog.FintanOrigin(settings))
	} else {
		u.Warn("fintan is not running (start it with 'gabija apply')")
	}
	s.containersStatus()
	want, _, err := s.wantedFintan()
	if err != nil {
		u.Warn("%v", err)
		want = have
	}
	if want == have {
		u.Line("   fintan %s", have)
	} else if s.keepsNewerFintan(want, have) {
		u.Line("   fintan %s (newer than the %s this gabija goes with, so it stays; 'gabija update' brings the gabija that goes with it)", have, want)
	} else {
		u.Line("   fintan %s (%s is wanted; 'gabija apply' installs it)", have, want)
	}
	rendered, _ := catalog.RenderFintan(settings)
	if old, err := os.ReadFile(catalog.FintanConfigFile); err == nil && bytes.Equal(old, []byte(rendered)) {
		u.OK("Configuration matches what is declared")
	} else {
		u.Warn("Configuration differs from what is declared; run 'gabija apply'")
	}
}

// FintanLogs follows fintan's log, replacing this process as Logs does.
func FintanLogs() error {
	return follow("-u", fintanUnit)
}
