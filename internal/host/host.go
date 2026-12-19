// SPDX-License-Identifier: AGPL-3.0-or-later

// Package host is one-time preparation of a box. Every step checks the
// current state by value and changes only what differs, so 'gabija setup'
// can be re-run at any point.
package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/release"
	"github.com/TaraTheStar/gabija/internal/sys"
	"github.com/TaraTheStar/gabija/internal/ui"
)

// ErrRebootNeeded means setup wrote boot arguments and cannot continue until
// the box has been restarted. It is the expected end of a first run, not a
// failure.
var ErrRebootNeeded = errors.New("reboot needed")

const (
	grubDropin = "/etc/default/grub.d/gabija.cfg"
	// grubConfig is what update-grub writes, and what the box boots by.
	grubConfig = "/boot/grub/grub.cfg"
	// SelfPath is where setup puts gabija itself, so it is on everyone's
	// PATH and the service account can run it.
	SelfPath = "/usr/local/bin/gabija"
)

// Setup prepares the machine and the service account.
func Setup(u *ui.UI, c *catalog.Catalog, version string) error {
	if err := preflight(u, c); err != nil {
		return err
	}
	// Before anything that can end the run: a first setup stops for a
	// reboot, and the person is told to run 'gabija setup' again, which
	// only works if gabija is on their PATH by then.
	if err := installSelf(u, version); err != nil {
		return err
	}
	memoryReport(u, c)
	if err := bootArgs(u, c); err != nil {
		return err
	}
	if err := packages(u); err != nil {
		return err
	}
	if err := serviceUser(u, c); err != nil {
		return err
	}
	return gpuAccess(u, c)
}

func preflight(u *ui.UI, c *catalog.Catalog) error {
	u.Say("Checking the machine")

	if !sys.Have("apt-get") {
		return errors.New("gabija supports Debian only (no apt-get here)")
	}

	cpu, _ := os.ReadFile("/proc/cpuinfo")
	if bytes.Contains(cpu, []byte("AI MAX")) {
		u.OK("Ryzen AI Max CPU")
	} else {
		u.Warn("This does not look like a Strix Halo box ('AI MAX' not in /proc/cpuinfo).")
		if err := u.Confirm("Continue anyway?"); err != nil {
			return err
		}
	}

	rel, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	kver := strings.TrimSpace(string(rel))
	if kernelOlder(kver, c.Settings.KernelMin) {
		return errors.New(oldKernel(kver, c.Settings.KernelMin, codename()))
	}
	u.OK("Kernel %s", kver)
	return nil
}

// codename is Debian's name for the release this box runs, such as trixie.
func codename() string {
	raw, _ := os.ReadFile("/etc/os-release")
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "VERSION_CODENAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// oldKernel says where a newer kernel comes from. Debian's stable release
// keeps the kernel it came out with, and its backports carry newer ones.
func oldKernel(have, min, release string) string {
	if release == "" {
		release = "stable"
	}
	return fmt.Sprintf(`kernel %s is too old; the GPU needs %s or newer.
    Debian's stable release keeps an older one and has newer ones in its
    backports. As root:
        echo 'deb http://deb.debian.org/debian %s-backports main' > /etc/apt/sources.list.d/backports.list
        apt update
        apt install -t %s-backports linux-image-amd64
    Then reboot and run 'gabija setup' again`, have, min, release, release)
}

// kernelOlder compares the major.minor of a kernel release string against a
// minimum of the same form.
func kernelOlder(release, min string) bool {
	rMaj, rMin := majorMinor(release)
	mMaj, mMin := majorMinor(min)
	return rMaj < mMaj || (rMaj == mMaj && rMin < mMin)
}

func majorMinor(v string) (int, int) {
	maj, rest, _ := strings.Cut(v, ".")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	a, _ := strconv.Atoi(maj)
	b, _ := strconv.Atoi(rest[:end])
	return a, b
}

// memoryReport says how the BIOS split memory. The BIOS decides how much is
// reserved for the GPU and Linux can only read it. A different split still
// works for models that fit, so this reports and warns instead of stopping.
func memoryReport(u *ui.UI, c *catalog.Catalog) {
	// The iGPU is not always card0 (a boot framebuffer can take that slot),
	// so take the largest pool across all cards.
	var vram, gtt uint64
	files, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	for _, f := range files {
		v := readUint(f)
		if v > vram {
			vram = v
			gtt = readUint(strings.TrimSuffix(f, "vram_total") + "gtt_total")
		}
	}
	vramGiB, gttGiB := int(vram>>30), int(gtt>>30)
	target := c.Settings.UMATargetGiB

	if vramGiB >= target-2 && vramGiB <= target+2 {
		u.OK("GPU memory: %d GiB dedicated, %d GiB shared", vramGiB, gttGiB)
		return
	}
	u.Warn("GPU memory: %d GiB dedicated (BIOS 'UMA Frame Buffer'), %d GiB shared.", vramGiB, gttGiB)
	u.Warn("The recommended models are tuned for %d GiB dedicated; large ones may fail to load.", target)
	u.Warn("To change it: BIOS -> Advanced -> AMD CBS -> NBIO -> GFX Configuration -> UMA Frame Buffer Size.")
}

func readUint(path string) uint64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	return n
}

// missingBootParams are the wanted kernel arguments absent from a command
// line.
func missingBootParams(cmdline string, want []string) []string {
	have := map[string]bool{}
	for _, f := range strings.Fields(cmdline) {
		have[f] = true
	}
	var missing []string
	for _, p := range want {
		if !have[p] {
			missing = append(missing, p)
		}
	}
	return missing
}

// grubDropinContent appends to whatever the box already has, so nothing a
// person or another tool put on the command line is lost. The variable is
// expanded by grub, not here.
func grubDropinContent(params []string) string {
	return "# Written by gabija. Edit boot_params in gabija.toml, not this file.\n" +
		`GRUB_CMDLINE_LINUX_DEFAULT="$GRUB_CMDLINE_LINUX_DEFAULT ` + strings.Join(params, " ") + "\"\n"
}

// grubBoots reports whether grub's own configuration has every argument.
func grubBoots(want []string) bool {
	raw, _ := os.ReadFile(grubConfig)
	return grubHas(string(raw), want)
}

func grubHas(config string, want []string) bool {
	for _, line := range strings.Split(config, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "linux" && len(missingBootParams(line, want)) == 0 {
			return true
		}
	}
	return false
}

func bootArgs(u *ui.UI, c *catalog.Catalog) error {
	u.Say("Kernel boot arguments")

	want := c.Settings.BootParams
	cmdline, _ := os.ReadFile("/proc/cmdline")
	missing := missingBootParams(string(cmdline), want)
	if len(missing) == 0 {
		u.OK("Active: %s", strings.Join(want, " "))
		return nil
	}
	if !sys.Have("update-grub") {
		return fmt.Errorf("update-grub not found. Add these to the kernel command line yourself and reboot: %s", strings.Join(want, " "))
	}

	content := []byte(grubDropinContent(want))
	old, err := os.ReadFile(grubDropin)
	// The file is only what update-grub reads. Whether it ran, and ran to
	// the end, shows in what it writes.
	if err == nil && bytes.Equal(old, content) && grubBoots(want) {
		u.Warn("Boot arguments are written but not active yet (missing: %s).", strings.Join(missing, " "))
	} else {
		u.Warn("Will add to the kernel command line: %s", strings.Join(want, " "))
		if err := u.Confirm("Write %s and update grub?", grubDropin); err != nil {
			return err
		}
		if err := sys.ReplaceFile(grubDropin, content, 0o644); err != nil {
			return err
		}
		if err := sys.Run("update-grub"); err != nil {
			return err
		}
		if !grubBoots(want) {
			return fmt.Errorf("update-grub ran, but %s does not have the arguments, so a reboot would change nothing. Something else on this box sets the kernel command line (look in /etc/default/grub and /etc/default/grub.d). Add these there: %s", grubConfig, strings.Join(want, " "))
		}
		u.OK("Boot arguments written")
	}

	fmt.Fprintf(u.Out, "\n    Reboot, then run 'gabija setup' again to continue.\n\n")
	// Never reboot unprompted: --yes is for answering questions, and a box
	// going down under someone is not a question it asked.
	if u.Interactive() && !u.AssumeYes {
		if yes, _ := u.Ask("Reboot now?"); yes {
			if err := sys.Run("reboot"); err != nil {
				return err
			}
		}
	}
	return ErrRebootNeeded
}

// missingPackages are the Debian packages the stack needs and the box lacks.
func missingPackages() []string {
	var need []string
	if !sys.Have("podman") {
		need = append(need, "podman")
	}
	if !sys.Have("pipx") {
		need = append(need, "pipx")
	}
	// Rootless podman cannot map user IDs without these helpers, and a
	// minimal install that skips recommended packages leaves them out.
	if !sys.Have("newuidmap") {
		need = append(need, "uidmap")
	}
	return need
}

// Unprepared says what 'gabija setup' would change on a box that was set up
// before. An update can bring new boot arguments, and applying it does not
// touch the host, so without being told nobody would know to run it.
func Unprepared(c *catalog.Catalog) []string {
	var out []string
	cmdline, _ := os.ReadFile("/proc/cmdline")
	if missing := missingBootParams(string(cmdline), c.Settings.BootParams); len(missing) > 0 {
		out = append(out, "kernel boot arguments not active: "+strings.Join(missing, " "))
	}
	if need := missingPackages(); len(need) > 0 {
		out = append(out, "packages not installed: "+strings.Join(need, " "))
	}
	return out
}

func packages(u *ui.UI) error {
	u.Say("Host packages")

	need := missingPackages()
	if len(need) == 0 {
		u.OK("podman, pipx, uidmap present")
		return nil
	}
	u.Warn("Missing: %s", strings.Join(need, " "))
	if err := u.Confirm("Install with apt?"); err != nil {
		return err
	}
	if err := sys.Run("apt-get", "update"); err != nil {
		return err
	}
	return sys.Run("apt-get", append([]string{"install", "-y"}, need...)...)
}

// serviceUser makes the account the model stack runs as. The whole stack
// belongs to one locked account: models, images, config and key never touch
// the admin's home, and removing the stack is removing the account.
func serviceUser(u *ui.UI, c *catalog.Catalog) error {
	name := c.Settings.ServiceUser
	u.Say("Service user '%s'", name)

	acct, err := sys.LookupAccount(name)
	switch {
	case err == nil:
		u.OK("User exists")
	case errors.Is(err, sys.ErrNoAccount):
		u.Warn("Will create user '%s' with a locked password.", name)
		if err := u.Confirm("Create it?"); err != nil {
			return err
		}
		if err := sys.Run("useradd", "--create-home", "--shell", "/bin/bash", name); err != nil {
			return err
		}
		u.OK("Created '%s'", name)
		if acct, err = sys.LookupAccount(name); err != nil {
			return err
		}
		c.RefreshPaths()
	default:
		return err
	}

	member := map[string]bool{}
	if usr, err := user.Lookup(name); err == nil {
		ids, _ := usr.GroupIds()
		for _, id := range ids {
			member[id] = true
		}
	}
	for _, g := range []string{"render", "video"} {
		grp, err := user.LookupGroup(g)
		if err != nil {
			return fmt.Errorf("no '%s' group on this system; the GPU devices cannot be shared without it", g)
		}
		if member[grp.Gid] {
			u.OK("In group '%s'", g)
			continue
		}
		if err := sys.Run("usermod", "-aG", g, name); err != nil {
			return err
		}
		u.OK("Added to group '%s'", g)
	}

	// Rootless podman needs a subordinate ID range. useradd normally
	// allocates one; allocate past every existing range when it did not.
	if r, err := sys.EnsureSubIDs(name); err != nil {
		return err
	} else if r == "" {
		u.OK("Subordinate ID ranges present")
	} else {
		u.OK("Allocated subordinate IDs %s", r)
	}

	enabled, err := sys.EnsureLinger(acct)
	if err != nil {
		return err
	}
	if enabled {
		u.OK("Enabled linger")
	} else {
		u.OK("Linger enabled")
	}
	u.OK("systemd user instance is up")
	return nil
}

// gpuAccess checks the devices directly instead of by launching an engine,
// so it works before any image is pulled and whatever tools an engine ships.
func gpuAccess(u *ui.UI, c *catalog.Catalog) error {
	acct, err := sys.LookupAccount(c.Settings.ServiceUser)
	if err != nil {
		return err
	}
	devs, _ := filepath.Glob("/dev/dri/renderD*")
	devs = append([]string{"/dev/kfd"}, devs...)
	bad := false
	for _, dev := range devs {
		if acct.Succeeds("test", "-r", dev, "-a", "-w", dev) {
			u.OK("%s can open %s", acct.Name, dev)
		} else {
			u.Warn("%s cannot open %s", acct.Name, dev)
			bad = true
		}
	}
	if bad {
		return errors.New("GPU devices are missing or not accessible. Check that the amdgpu driver is loaded (ls -l /dev/kfd /dev/dri) and the group memberships above")
	}
	return nil
}

// installSelf copies the running binary to SelfPath when it is not already
// that file, so a binary run once from a download directory ends up where
// 'gabija update' and everyone's PATH expect it.
func installSelf(u *ui.UI, version string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	wrote, err := installSelfAt(exe, SelfPath, version, versionOf)
	if err != nil || !wrote {
		return err
	}
	u.Say("gabija")
	u.OK("Installed at %s", SelfPath)
	return nil
}

// installSelfAt puts the binary at exe in place at self, and reports whether
// it wrote. A release is not put in the place of a newer one. The download
// somebody set the box up from stays where they unpacked it, and running it
// again later would take the box back to what that release recommended, an
// older fintan over data a newer one has changed included.
func installSelfAt(exe, self, version string, versionOf func(path string) string) (bool, error) {
	if exe == self {
		return false, nil
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return false, err
	}
	if old, err := os.ReadFile(self); err == nil {
		if bytes.Equal(old, data) {
			return false, nil
		}
		if err := olderThanInstalled(exe, self, version, "setup", versionOf); err != nil {
			return false, err
		}
	}
	return true, sys.ReplaceFile(self, data, 0o755)
}

// olderThanInstalled is the refusal a release gives when the box has a
// newer one in place.
func olderThanInstalled(exe, self, version, command string, versionOf func(path string) string) error {
	if !installedApart(exe, self) {
		return nil
	}
	have := versionOf(self)
	if !release.Older(version, have) {
		return nil
	}
	return fmt.Errorf(`this is gabija %s, at %s, and the gabija this box uses is the newer %s, at %s.
    Nothing has been changed. Run the newer one, which is the plain command:
        gabija %s
    This copy is no longer needed and can be deleted`, version, exe, have, self, command)
}

// OlderThanInstalled refuses to apply from a release older than the gabija
// in place on the box. What a release applies is the channel it carries,
// and an old copy would take the box back to what that one recommended.
func OlderThanInstalled(version string) error {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil
	}
	return olderThanInstalled(exe, SelfPath, version, "apply", versionOf)
}

// versionOf asks a gabija on disk which version it is, "" when it does not
// say.
func versionOf(path string) string {
	out, err := sys.Output(path, "--version")
	if err != nil {
		return ""
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// InstalledApart reports whether this box has a gabija in place at SelfPath
// that is not the one running.
func InstalledApart() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return false
	}
	return installedApart(exe, SelfPath)
}

func installedApart(exe, self string) bool {
	st, err := os.Stat(self)
	return exe != self && err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}
