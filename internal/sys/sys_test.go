// SPDX-License-Identifier: AGPL-3.0-or-later

package sys

import (
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Running as another account needs root. Inside a rootless user namespace
// ('podman unshare go test ./internal/sys/') this process is root over a
// range of mapped IDs, which is enough to exercise the real code path.
func TestAccountFiles(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root; run under 'podman unshare'")
	}
	a, err := LookupAccount("daemon")
	if err != nil {
		t.Skip("no 'daemon' account to run as")
	}
	dir, err := os.MkdirTemp("/tmp", "gabija-sys-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chown(dir, int(a.UID), int(a.GID)); err != nil {
		t.Fatal(err)
	}
	a.Home = dir

	if who, err := a.Output("id", "-u"); err != nil || who != "1" {
		t.Fatalf("command ran as uid %q (%v), want the account's", who, err)
	}
	if pwd, _ := a.Output("pwd"); pwd != dir {
		t.Errorf("command started in %q, want the account's home", pwd)
	}
	if home, _ := a.Output("sh", "-c", "echo $HOME:$XDG_RUNTIME_DIR"); home != dir+":/run/user/1" {
		t.Errorf("environment = %q", home)
	}

	path := dir + "/.config/app/secret"
	if wrote, err := a.WriteFileIfChanged(path, []byte("one\n"), 0o600); err != nil || !wrote {
		t.Fatalf("first write: wrote=%v err=%v", wrote, err)
	}
	if wrote, err := a.WriteFileIfChanged(path, []byte("one\n"), 0o600); err != nil || wrote {
		t.Errorf("identical write: wrote=%v err=%v, want no write", wrote, err)
	}
	if wrote, _ := a.WriteFileIfChanged(path, []byte("two\n"), 0o600); !wrote {
		t.Error("changed content was not written")
	}
	if got, err := a.ReadFile(path); err != nil || string(got) != "two\n" {
		t.Errorf("read back %q (%v)", got, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}
	if !a.Exists(path) || a.Exists(path+".gabija-new") {
		t.Error("the temporary file was left behind, or the target is missing")
	}

	// A file the account cannot reach is refused, not read with root's
	// privilege.
	private, err := os.MkdirTemp("/tmp", "gabija-root-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(private)
	os.WriteFile(private+"/f", []byte("root only"), 0o600)
	if _, err := a.ReadFile(private + "/f"); err == nil {
		t.Error("read a file the account has no access to")
	}
	if err := a.WriteFile(private+"/g", []byte("x"), 0o600); err == nil {
		t.Error("wrote into a directory the account has no access to")
	}
}

func TestSubIDs(t *testing.T) {
	subuid := "user:100000:65536\nother:165536:65536\n"
	if !hasSubIDs(subuid, "other") || hasSubIDs(subuid, "oth") || hasSubIDs(subuid, "llama") {
		t.Error("hasSubIDs matched the wrong names")
	}
	if got := nextSubID(subuid, "user:100000:65536\n"); got != 231072 {
		t.Errorf("next = %d, want the end of the highest range", got)
	}
	if got := nextSubID("", ""); got != 100000 {
		t.Errorf("next on an empty system = %d", got)
	}
}

func TestUnreachableSaysWhatWentWrong(t *testing.T) {
	for name, tc := range map[string]struct {
		err         error
		says, omits string
	}{
		"a name that does not resolve": {&net.DNSError{Err: "no such host", Name: "x.example", IsNotFound: true}, "name server", "IPv4"},
		"a lookup that timed out":      {&net.DNSError{Err: "timeout", Name: "x.example", IsTimeout: true}, "name server", "IPv4"},
		"no answer":                    {&net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}, "IPv4", "name server"},
		"no route":                     {&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}, "IPv4", "name server"},
		"refused":                      {&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "refused", "IPv4"},
	} {
		got := unreachable("x.example", tc.err)
		if !strings.Contains(got.Error(), tc.says) || strings.Contains(got.Error(), tc.omits) || !errors.Is(got, tc.err) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestFullPath(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/usr/sbin")
	FullPath()
	if got := os.Getenv("PATH"); got != "/usr/bin:/usr/sbin:/usr/local/sbin:/sbin" {
		t.Errorf("PATH = %s", got)
	}
}

// Root's own check is that everything above the directory is root's; here
// it is this account's, below a directory of the test's.
func TestOpenApart(t *testing.T) {
	self := uint32(os.Getuid())
	base := t.TempDir()
	os.Chmod(base, 0o755)
	open := func(dir string) error {
		f, err := openApart(base, dir, self)
		if err == nil {
			f.Close()
		}
		return err
	}
	refused := func(dir, at string, link bool) {
		t.Helper()
		var apart *NotApartError
		if err := open(dir); !errors.As(err, &apart) || apart.Path != at || apart.Link != link {
			t.Errorf("%s: err = %v, want it refused at %s", dir, err, at)
		}
	}

	// A directory that is not there yet is made, with what is above it.
	drive := filepath.Join(base, "mnt", "drive")
	if err := open(drive); err != nil {
		t.Fatalf("a new directory: %v", err)
	}
	if st, err := os.Lstat(drive); err != nil || !st.IsDir() {
		t.Fatalf("the directory was not made: %v", err)
	}

	// A link where the directory should be leads wherever its maker chose.
	system := filepath.Join(base, "system")
	os.Mkdir(system, 0o755)
	os.Symlink(system, filepath.Join(base, "mnt", "models"))
	refused(filepath.Join(base, "mnt", "models"), filepath.Join(base, "mnt", "models"), true)
	refused(filepath.Join(base, "mnt", "models", "below"), filepath.Join(base, "mnt", "models"), true)
	if entries, _ := os.ReadDir(system); len(entries) != 0 {
		t.Error("something was made through the link")
	}

	// A directory others can write to is one they can put a link in.
	shared := filepath.Join(base, "shared")
	os.Mkdir(shared, 0o755)
	os.Chmod(shared, 0o777)
	refused(filepath.Join(shared, "models"), shared, false)
	if _, err := os.Lstat(filepath.Join(shared, "models")); err == nil {
		t.Error("a directory was made where others can write")
	}

	// And so is one that belongs to somebody else.
	if f, err := openApart(base, drive, self+1); err == nil {
		f.Close()
		t.Error("a directory below another account's was opened")
	}

	if err := open(filepath.Join(base, "..", "elsewhere")); err == nil {
		t.Error("a path that climbs out was opened")
	}
	os.WriteFile(filepath.Join(base, "file"), nil, 0o644)
	if err := open(filepath.Join(base, "file", "models")); err == nil {
		t.Error("a path through a file was opened")
	}
}

// A command run for an account is the leader of a session of its own, which
// is what leaves it without the terminal gabija was started on.
func TestAccountCommandsRunAwayFromTheTerminal(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Skip("no account to run as")
	}
	a, err := LookupAccount(me.Username)
	if err != nil {
		t.Skip("no account to run as")
	}
	a.Home = t.TempDir()

	const session = `echo $$; cut -d' ' -f6 /proc/$$/stat`
	out, err := a.Output("sh", "-c", session)
	pid, sid, _ := strings.Cut(out, "\n")
	if err != nil || pid == "" || pid != sid {
		t.Errorf("Output: process %q is in session %q (%v), want one of its own", pid, sid, err)
	}

	seen := filepath.Join(a.Home, "seen")
	if err := a.Run("sh", "-c", "{ "+session+"; readlink /proc/$$/fd/0; } > "+seen); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(seen)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 || lines[0] != lines[1] || lines[2] != "/dev/null" {
		t.Errorf("Run: process, session and what it reads from = %q", lines)
	}

	if !a.Succeeds("sh", "-c", `test "$(cut -d' ' -f6 /proc/$$/stat)" = $$`) {
		t.Error("Succeeds: the command shared gabija's session")
	}
	if err := a.WriteFile(filepath.Join(a.Home, "f"), []byte("x"), 0o600); err != nil {
		t.Error(err)
	}
	if got, err := a.ReadFile(filepath.Join(a.Home, "f")); err != nil || string(got) != "x" {
		t.Errorf("read back %q (%v)", got, err)
	}
}
