// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TaraTheStar/gabija/internal/sys"
)

// owed is a restart a service needs to pick up something already changed on
// disk. It is a file, so that a run that fails further on does not forget
// it: the next one finds nothing left to change and would say all is well
// while the service runs on as before.
type owed string

func (s *Stack) owedBy(service string) owed {
	return owed(filepath.Join(s.Cat.Paths.StateDir, service+".restart"))
}

func (o owed) mark() error { return sys.ReplaceFile(string(o), nil, 0o644) }

func (o owed) is() bool {
	_, err := os.Stat(string(o))
	return err == nil
}

func (o owed) done() error {
	if err := os.Remove(string(o)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// A service that cannot start is started again every few seconds, and looks
// to be running each time it is tried. So it counts as up once it has been
// the same process for a while.
const (
	upLooks  = 30
	upInARow = 5
)

// staysUp looks at a service once a second and reports whether it settled.
// look gives its process, "" or "0" for none, and whether it answers.
func staysUp(look func() (pid string, answers bool), pause func()) bool {
	last, run := "", 0
	for range upLooks {
		pid, answers := look()
		switch {
		case pid == "" || pid == "0" || !answers:
			last, run = "", 0
		case pid == last:
			run++
		default:
			last, run = pid, 1
		}
		if run == upInARow {
			return true
		}
		pause()
	}
	return false
}

func aSecond() { time.Sleep(time.Second) }

func answersAt(address string) bool {
	conn, err := net.DialTimeout("tcp", address, 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// mainPID asks systemd for a service's process.
func mainPID(run func(name string, args ...string) (string, error), args ...string) string {
	out, _ := run("systemctl", append([]string{"show", "--property=MainPID", "--value"}, args...)...)
	return strings.TrimSpace(out)
}
