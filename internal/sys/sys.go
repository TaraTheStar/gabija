// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sys runs commands and touches files on the box, either as root or
// as one of the unprivileged accounts the stack runs under.
package sys

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Run runs a command as the current user (root, for every caller that
// changes the box) with its output going to the terminal.
func Run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return describe(cmd, cmd.Run())
}

// Output runs a command and returns what it printed, trimmed.
func Output(name string, args ...string) (string, error) {
	return output(exec.Command(name, args...), (*exec.Cmd).Run)
}

func output(cmd *exec.Cmd, run func(*exec.Cmd) error) (string, error) {
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := run(cmd); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg != "" {
			return "", fmt.Errorf("%s: %w: %s", filepath.Base(cmd.Path), err, msg)
		}
		return "", describe(cmd, err)
	}
	return strings.TrimSpace(out.String()), nil
}

func describe(cmd *exec.Cmd, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", strings.Join(cmd.Args, " "), err)
}

// Succeeds runs a command, discarding output, and reports whether it exited
// zero.
func Succeeds(name string, args ...string) bool {
	return exec.Command(name, args...).Run() == nil
}

// FullPath puts the administrator's directories on PATH. 'su' without a
// dash leaves them off, and useradd and update-grub are in them.
func FullPath() {
	path := filepath.SplitList(os.Getenv("PATH"))
	for _, dir := range []string{"/usr/local/sbin", "/usr/sbin", "/sbin"} {
		if !slices.Contains(path, dir) {
			path = append(path, dir)
		}
	}
	_ = os.Setenv("PATH", strings.Join(path, string(filepath.ListSeparator)))
}

// Have reports whether a program is on PATH.
func Have(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// Account is an unprivileged user the stack runs under.
type Account struct {
	Name string
	UID  uint32
	GID  uint32
	Home string
}

// ErrNoAccount means the user does not exist yet.
var ErrNoAccount = errors.New("no such user")

func LookupAccount(name string) (*Account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		var unknown user.UnknownUserError
		if errors.As(err, &unknown) {
			return nil, ErrNoAccount
		}
		return nil, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	return &Account{Name: name, UID: uint32(uid), GID: uint32(gid), Home: u.HomeDir}, nil
}

// RuntimeDir is the account's systemd runtime directory, where its session
// bus and rootless podman's state live.
func (a *Account) RuntimeDir() string { return fmt.Sprintf("/run/user/%d", a.UID) }

// groups reads the account's supplementary groups afresh, so a membership
// added a moment ago (render, video) applies to the very next command with
// no session to log out of.
func (a *Account) groups() []uint32 {
	out := []uint32{a.GID}
	u, err := user.LookupId(strconv.FormatUint(uint64(a.UID), 10))
	if err != nil {
		return out
	}
	ids, err := u.GroupIds()
	if err != nil {
		return out
	}
	for _, id := range ids {
		if n, err := strconv.ParseUint(id, 10, 32); err == nil && uint32(n) != a.GID {
			out = append(out, uint32(n))
		}
	}
	return out
}

// Command prepares a command to run as the account with what a login
// session would give it: the runtime dir and bus that rootless podman and
// 'systemctl --user' need, and ~/.local/bin for pipx-installed tools. It
// starts in the account's home, because podman refuses to start from a
// directory its user cannot enter.
//
// Run, Output and the rest start it away from gabija's terminal. A caller
// that runs it directly leaves it the terminal, which only a command the
// person is to type into should have.
func (a *Account) Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Env = []string{
		"HOME=" + a.Home,
		"USER=" + a.Name,
		"LOGNAME=" + a.Name,
		"XDG_RUNTIME_DIR=" + a.RuntimeDir(),
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + a.RuntimeDir() + "/bus",
		"PATH=" + a.Home + "/.local/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
	}
	if term := os.Getenv("TERM"); term != "" {
		cmd.Env = append(cmd.Env, "TERM="+term)
	}
	// PATH above is the account's, and exec.Command resolved name against
	// ours; resolve again so a tool in the account's ~/.local/bin is found.
	if !strings.Contains(name, "/") {
		for _, dir := range []string{a.Home + "/.local/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				cmd.Path, cmd.Err = p, nil
				break
			}
		}
	}
	cmd.Dir = "/"
	if st, err := os.Stat(a.Home); err == nil && st.IsDir() {
		cmd.Dir = a.Home
	}
	// Someone running gabija as the account itself needs no switch, and
	// could not make one.
	if os.Geteuid() != int(a.UID) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{Uid: a.UID, Gid: a.GID, Groups: a.groups()},
		}
	}
	return cmd
}

// runApart runs a command away from the terminal gabija was started on.
//
// The terminal is root's. A program that has it as its own can put typing
// into it, which root's shell then runs, and what runs here belongs to an
// account that serves the network. So the command gets a session of its
// own, which has no terminal; it may still print to this one.
//
// Ctrl-C reaches only what shares the terminal, so it is passed on here,
// and gabija then stops the way it would have had the signal been its own.
func runApart(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true

	stop := []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, stop...)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var stopped os.Signal
	for {
		select {
		case sig := <-sigs:
			stopped = sig
			// To everything the command started, which is its session.
			_ = syscall.Kill(-cmd.Process.Pid, sig.(syscall.Signal))
		case err := <-done:
			if stopped != nil {
				signal.Stop(sigs)
				signal.Reset(stopped)
				_ = syscall.Kill(os.Getpid(), stopped.(syscall.Signal))
				time.Sleep(time.Second)
				os.Exit(1)
			}
			return err
		}
	}
}

// Run runs a command as the account with its output going to the terminal.
// It is given nothing to read: no command gabija runs this way asks
// anything.
func (a *Account) Run(name string, args ...string) error {
	cmd := a.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return describe(cmd, runApart(cmd))
}

// Output runs a command as the account and returns what it printed.
func (a *Account) Output(name string, args ...string) (string, error) {
	return output(a.Command(name, args...), runApart)
}

// Succeeds runs a command as the account, discarding output, and reports
// whether it exited zero.
func (a *Account) Succeeds(name string, args ...string) bool {
	return runApart(a.Command(name, args...)) == nil
}

// Exists reports whether the account can see a path.
func (a *Account) Exists(path string) bool { return a.Succeeds("test", "-e", path) }

// ReadFile reads a file as the account.
//
// Files in an account's home are read and written as that account and never
// as root: the account also runs a network-facing service, and a root
// process that follows a path the account controls can be steered into
// reading or overwriting something else.
func (a *Account) ReadFile(path string) ([]byte, error) {
	cmd := a.Command("cat", "--", path)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := runApart(cmd); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out.Bytes(), nil
}

// WriteFile replaces a file as the account, creating its directory. The new
// content is written beside the target and renamed over it, so a reader
// never sees half a file.
func (a *Account) WriteFile(path string, data []byte, mode os.FileMode) error {
	const script = `set -e
mkdir -p -- "$(dirname -- "$1")"
umask 077
cat > "$1.gabija-new"
chmod "$2" "$1.gabija-new"
mv -f -- "$1.gabija-new" "$1"`
	cmd := a.Command("sh", "-c", script, "sh", path, fmt.Sprintf("%04o", mode.Perm()))
	cmd.Stdin = bytes.NewReader(data)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := runApart(cmd); err != nil {
		return fmt.Errorf("write %s: %w: %s", path, err, strings.TrimSpace(errb.String()))
	}
	return nil
}

// WriteFileIfChanged writes only when the content differs, and reports
// whether it wrote, so callers can tell whether anything downstream needs
// restarting.
func (a *Account) WriteFileIfChanged(path string, data []byte, mode os.FileMode) (bool, error) {
	if old, err := a.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	return true, a.WriteFile(path, data, mode)
}

// ReplaceFile atomically replaces a root-owned file.
func ReplaceFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// NotApartError says why root will not act on a directory: something on the
// way to it is not root's alone.
type NotApartError struct {
	// Path is the directory or link that is in the way.
	Path string
	// Link says it is a symbolic link.
	Link bool
}

func (e *NotApartError) Error() string {
	if e.Link {
		return e.Path + " is a symbolic link"
	}
	return e.Path + " can be changed by somebody other than root"
}

// OpenApart makes a directory when it is missing and opens it, for root to
// act on through what it opened: to look inside, or to hand it to an
// account.
//
// Root acting on a path by name goes wherever the path leads at that
// moment, and an account that can change any part of the path can lead it
// somewhere else: to a directory of the system's, which root would then
// hand over. So every directory above this one has to be root's and
// writable by nobody else, no part of the path may be a link, and the
// directory itself is opened without following one.
func OpenApart(dir string) (*os.File, error) { return openApart("/", dir, 0) }

// openApart is OpenApart for the part of the path below base, with self as
// the owner everything above the directory must have.
func openApart(base, dir string, self uint32) (*os.File, error) {
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("%s is not a directory below %s", dir, base)
	}
	above := []string{base}
	for at, parts := base, strings.Split(rel, "/"); len(parts) > 1; parts = parts[1:] {
		at = filepath.Join(at, parts[0])
		above = append(above, at)
	}
	// Whatever is there already is looked at before anything is made, so
	// that nothing is made inside a directory somebody else can change.
	// What is then made is root's own.
	for range 2 {
		for _, path := range above {
			st, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				return nil, err
			}
			owner, _ := st.Sys().(*syscall.Stat_t)
			switch {
			case st.Mode()&os.ModeSymlink != 0:
				return nil, &NotApartError{Path: path, Link: true}
			case !st.IsDir():
				return nil, fmt.Errorf("%s is not a directory", path)
			case owner == nil || owner.Uid != self || st.Mode().Perm()&0o022 != 0:
				return nil, &NotApartError{Path: path}
			}
		}
		if st, err := os.Lstat(dir); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return nil, &NotApartError{Path: dir, Link: true}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
}

// NeedHost probes a host at the moment something must be fetched from it, so
// a box that already has every artifact converges without any network at
// all. A bare TCP connect is the right test: the failure this guards against
// is an IPv4 connect timeout, which otherwise shows up as a download stuck
// at zero bytes with no error.
func NeedHost(host string) error {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "443"), 10*time.Second)
	if err == nil {
		conn.Close()
		return nil
	}
	return unreachable(host, err)
}

// unreachable says why a host could not be reached and what to look at. A
// name that does not resolve and a connection that is never answered have
// nothing to do with one another.
func unreachable(host string, err error) error {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf(`cannot find %s: %w
    This box could not look the name up. Check that it is on the network and
    which name server it asks (cat /etc/resolv.conf)`, host, err)
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
		return fmt.Errorf(`cannot reach %s: %w
    If other sites work, look at IPv4: some of the hosts gabija downloads from
    have no IPv6 address, so a box with working IPv6 and broken IPv4 fails
    only here. Try: curl -4 https://1.1.1.1/`, host, err)
	}
	return fmt.Errorf("cannot reach %s: %w", host, err)
}

// EnsureLinger makes the account's systemd instance start now and at every
// boot, so its services run with nobody logged in, and waits for the
// instance to come up. It reports whether linger had to be turned on.
func EnsureLinger(a *Account) (enabled bool, err error) {
	if out, _ := Output("loginctl", "show-user", a.Name); !strings.Contains(out, "Linger=yes") {
		if err := Run("loginctl", "enable-linger", a.Name); err != nil {
			return false, err
		}
		enabled = true
	}
	// The instance comes up asynchronously.
	bus := a.RuntimeDir() + "/bus"
	for i := 0; i < 10; i++ {
		if st, err := os.Stat(bus); err == nil && st.Mode()&os.ModeSocket != 0 {
			return enabled, nil
		}
		time.Sleep(time.Second)
	}
	return enabled, fmt.Errorf("the systemd user instance for %s did not start. Check: systemctl status user@%d", a.Name, a.UID)
}

// EnsureSubIDs gives the account a subordinate ID range when it has none,
// which rootless podman needs. useradd normally allocates one, and does not
// for a system account; the range is then taken past every existing one. It
// returns the range it allocated, or "" when one was already there.
func EnsureSubIDs(name string) (string, error) {
	subuid, _ := os.ReadFile("/etc/subuid")
	subgid, _ := os.ReadFile("/etc/subgid")
	if hasSubIDs(string(subuid), name) && hasSubIDs(string(subgid), name) {
		return "", nil
	}
	start := nextSubID(string(subuid), string(subgid))
	r := fmt.Sprintf("%d-%d", start, start+65535)
	if err := Run("usermod", "--add-subuids", r, "--add-subgids", r, name); err != nil {
		return "", err
	}
	return r, nil
}

func hasSubIDs(file, name string) bool {
	for _, line := range strings.Split(file, "\n") {
		if strings.HasPrefix(line, name+":") {
			return true
		}
	}
	return false
}

// nextSubID is the first ID past every range already handed out in either
// file, and never below the conventional floor.
func nextSubID(files ...string) int {
	next := 100000
	for _, file := range files {
		for _, line := range strings.Split(file, "\n") {
			f := strings.Split(line, ":")
			if len(f) != 3 {
				continue
			}
			start, err1 := strconv.Atoi(f[1])
			count, err2 := strconv.Atoi(f[2])
			if err1 == nil && err2 == nil && start+count > next {
				next = start + count
			}
		}
	}
	return next
}
