// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/sys"
)

// containersAccount is the account fintan's containers run under, created
// when missing. Whoever holds podman can put any file of its account's in a
// container, so it is not fintan's, which holds everything its people have
// said, nor the model server's, which holds a key. Nothing logs in as it.
func (s *Stack) containersAccount(create bool) (*sys.Account, error) {
	name := s.Cat.Settings.FintanContainersUser
	acct, err := sys.LookupAccount(name)
	if errors.Is(err, sys.ErrNoAccount) && create {
		if err := sys.Run("useradd", "--system", "--create-home", "--home-dir", catalog.ContainersHome,
			"--shell", "/usr/sbin/nologin", name); err != nil {
			return nil, err
		}
		s.UI.OK("Created the account '%s'", name)
		acct, err = sys.LookupAccount(name)
	}
	if err != nil {
		return nil, err
	}
	if acct.Home != catalog.ContainersHome {
		return nil, fmt.Errorf("the account '%s' exists with its home at %s, so it is not the one gabija makes for fintan's containers. Set fintan_containers_user in /etc/gabija/gabija.toml to another name", name, acct.Home)
	}
	if create {
		if err := os.Chmod(acct.Home, 0o700); err != nil {
			return nil, err
		}
		if _, err := sys.EnsureSubIDs(name); err != nil {
			return nil, err
		}
		if _, err := sys.EnsureLinger(acct); err != nil {
			return nil, err
		}
	}
	return acct, nil
}

func containersActive(acct *sys.Account) bool {
	return acct.Succeeds("systemctl", "--user", "is-active", "--quiet", catalog.ContainersUnit) &&
		acct.Succeeds("test", "-S", catalog.ContainersSocket)
}

// pullContainersImage brings what fintan's containers are made from onto
// the box.
func (s *Stack) pullContainersImage(settings map[string]any) error {
	if !s.Cat.RunsContainers() {
		return nil
	}
	acct, err := s.containersAccount(true)
	if err != nil {
		return err
	}
	if image := catalog.ContainersImage(settings); !acct.Succeeds("podman", "image", "exists", image) {
		s.UI.Warn("Pulling %s", image)
		return acct.Run("podman", "pull", image)
	}
	return nil
}

// applyContainers runs the process that starts fintan's containers. It
// comes after fintan's binary and configuration are in place, since it runs
// on both, and before fintan is started. restart is marked when either is
// new.
func (s *Stack) applyContainers(restart owed) error {
	if !s.Cat.RunsContainers() {
		return errors.Join(s.retireContainers(), restart.done())
	}
	u := s.UI
	acct, err := s.containersAccount(true)
	if err != nil {
		return err
	}

	want := []byte(catalog.ContainersTmpfilesContent(acct.Name))
	if old, err := os.ReadFile(catalog.ContainersTmpfiles); err != nil || !bytes.Equal(old, want) {
		if err := restart.mark(); err != nil {
			return err
		}
		if err := sys.ReplaceFile(catalog.ContainersTmpfiles, want, 0o644); err != nil {
			return err
		}
	}
	if err := sys.Run("systemd-tmpfiles", "--create", catalog.ContainersTmpfiles); err != nil {
		return err
	}

	wrote, err := acct.WriteFileIfChanged(catalog.ContainersUnitFile, []byte(catalog.ContainersUnitContent()), 0o644)
	if err != nil {
		return err
	}
	if wrote {
		if err := restart.mark(); err != nil {
			return err
		}
	}
	if err := acct.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if !acct.Succeeds("systemctl", "--user", "is-enabled", "--quiet", catalog.ContainersUnit) {
		if _, err := acct.Output("systemctl", "--user", "enable", catalog.ContainersUnit); err != nil {
			return err
		}
	}
	if !restart.is() && containersActive(acct) {
		return nil
	}
	// Stops whatever is running in a container. Their files stay.
	if err := acct.Run("systemctl", "--user", "restart", catalog.ContainersUnit); err != nil {
		return err
	}
	for i := 0; i < 10; i++ {
		if containersActive(acct) {
			if err := restart.done(); err != nil {
				return err
			}
			u.OK("People you give containers to can have code run, under the account '%s'", acct.Name)
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("the process that starts fintan's containers did not come up. See: journalctl _UID=%d -n 50", acct.UID)
}

// retireContainers stops that process on a box that no longer turns it on.
// The account is left, and unlike the search service's it holds something:
// the files people had kept in their containers.
func (s *Stack) retireContainers() error {
	acct, err := s.containersAccount(false)
	if err != nil || !acct.Exists(catalog.ContainersUnitFile) {
		// No account, or one that is not gabija's, or nothing installed.
		return nil
	}
	u := s.UI
	acct.Succeeds("systemctl", "--user", "disable", "--now", catalog.ContainersUnit)
	if err := acct.Run("rm", "-f", "--", catalog.ContainersUnitFile); err != nil {
		return err
	}
	if err := acct.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := os.Remove(catalog.ContainersTmpfiles); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	u.OK("fintan_containers is no longer on: fintan runs no code")
	u.Line("Files people kept in their containers are still held by the account '%s'.", acct.Name)
	u.Line("'userdel --remove %s' deletes them for good.", acct.Name)
	return nil
}

func (s *Stack) containersStatus() {
	acct, err := s.containersAccount(false)
	installed := err == nil && acct.Exists(catalog.ContainersUnitFile)
	u := s.UI
	switch {
	case !s.Cat.RunsContainers() && !installed:
	case !s.Cat.RunsContainers():
		u.Warn("Containers are installed but no longer turned on; 'gabija apply' stops them")
	case !installed:
		u.Warn("Containers are turned on but not installed (install them with 'gabija apply')")
	case containersActive(acct):
		u.OK("It can run code in containers, under the account '%s'", acct.Name)
	default:
		u.Warn("What starts its containers is not running (start it with 'gabija apply'). See: journalctl _UID=%d -n 50", acct.UID)
	}
}

// ContainersLogs follows the log of what starts fintan's containers. The
// unit is in its account's own session, and has a name nothing else does.
func ContainersLogs() error {
	return follow("_SYSTEMD_USER_UNIT=" + catalog.ContainersUnit)
}
