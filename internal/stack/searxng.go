// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/sys"
)

// searxngAccount is the account the search service runs under, created when
// missing. It is the service's own because the service reads whatever
// search engines send back, all day: it is kept from the model server's key
// and from everything fintan's people have said. Nothing logs in as it.
func (s *Stack) searxngAccount(create bool) (*sys.Account, error) {
	name := s.Cat.Settings.SearXNGUser
	acct, err := sys.LookupAccount(name)
	if errors.Is(err, sys.ErrNoAccount) && create {
		if err := sys.Run("useradd", "--system", "--create-home", "--home-dir", catalog.SearXNGHome,
			"--shell", "/usr/sbin/nologin", name); err != nil {
			return nil, err
		}
		s.UI.OK("Created the account '%s'", name)
		acct, err = sys.LookupAccount(name)
	}
	if err != nil {
		return nil, err
	}
	// Everything gabija does for the search service is under this one
	// directory, so an account of the same name that lives elsewhere is
	// somebody else's.
	if acct.Home != catalog.SearXNGHome {
		return nil, fmt.Errorf("the account '%s' exists with its home at %s, so it is not the one gabija makes for the search service. Set searxng_user in /etc/gabija/gabija.toml to another name", name, acct.Home)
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

func searxngActive(acct *sys.Account) bool {
	return acct.Succeeds("systemctl", "--user", "is-active", "--quiet", catalog.SearXNGUnit)
}

// searxngAnswers reports whether the service answers on this box.
func searxngAnswers(endpoint string) bool {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(endpoint + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// applySearXNG runs the search service for a box that turned it on, and
// takes it away from one that no longer does. It comes before fintan, whose
// configuration names it.
func (s *Stack) applySearXNG() error {
	set := s.Cat.Settings
	if !s.Cat.RunsSearXNG() {
		// A fintan that is no longer turned on goes on running, and goes on
		// searching through this.
		if set.SearXNG && !set.RunsFintan() && s.fintanPresent() {
			return nil
		}
		return s.retireSearXNG()
	}
	u := s.UI
	u.Say("Web search")

	_, lookupErr := sys.LookupAccount(set.SearXNGUser)
	first := errors.Is(lookupErr, sys.ErrNoAccount)
	acct, err := s.searxngAccount(true)
	if err != nil {
		return err
	}

	if !acct.Succeeds("podman", "image", "exists", set.SearXNGImage) {
		u.Warn("Pulling %s", set.SearXNGImage)
		if err := acct.Run("podman", "pull", set.SearXNGImage); err != nil {
			return err
		}
	}

	secret, err := acct.ReadFile(catalog.SearXNGSecretFile)
	if err != nil || len(bytes.TrimSpace(secret)) == 0 {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		secret = []byte(hex.EncodeToString(raw) + "\n")
		if err := acct.WriteFile(catalog.SearXNGSecretFile, secret, 0o600); err != nil {
			return err
		}
	}

	restart := s.owedBy("searxng")
	// The settings carry the secret, so they are the account's alone; the
	// container's own user is this account seen from inside.
	settingsNew, err := acct.WriteFileIfChanged(catalog.SearXNGSettingsFile,
		[]byte(catalog.SearXNGSettings(strings.TrimSpace(string(secret)))), 0o600)
	if err != nil {
		return err
	}
	wrote, err := acct.WriteFileIfChanged(catalog.SearXNGUnitFile, []byte(catalog.SearXNGUnitContent(&set)), 0o644)
	if err != nil {
		return err
	}
	if settingsNew || wrote {
		if err := restart.mark(); err != nil {
			return err
		}
	}
	if err := acct.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if !acct.Succeeds("systemctl", "--user", "is-enabled", "--quiet", catalog.SearXNGUnit) {
		if _, err := acct.Output("systemctl", "--user", "enable", catalog.SearXNGUnit); err != nil {
			return err
		}
	}

	switch {
	case !searxngActive(acct):
		if err := acct.Run("systemctl", "--user", "start", catalog.SearXNGUnit); err != nil {
			return err
		}
	case restart.is():
		if err := acct.Run("systemctl", "--user", "restart", catalog.SearXNGUnit); err != nil {
			return err
		}
	default:
		if searxngAnswers(set.SearXNGEndpoint()) {
			u.OK("Running; nothing changed")
			return nil
		}
	}
	if err := restart.done(); err != nil {
		return err
	}
	for i := 0; i < 30; i++ {
		if searxngAnswers(set.SearXNGEndpoint()) {
			u.OK("fintan's personas can search the web, through a search service on this box (port %d, reachable from the box only)", set.SearXNGPort)
			if first {
				u.Line("What they search for goes out to search engines from this house's address.")
			}
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("the search service did not come up. See: journalctl _UID=%d -n 50", acct.UID)
}

// retireSearXNG stops the search service on a box that no longer turns it
// on. The account and the image are left: they hold nothing of anyone's,
// and a box that turns it on again starts at once.
func (s *Stack) retireSearXNG() error {
	acct, err := s.searxngAccount(false)
	if err != nil || !acct.Exists(catalog.SearXNGUnitFile) {
		// No account, or one that is not gabija's, or nothing installed.
		return nil
	}
	u := s.UI
	u.Say("Web search")
	acct.Succeeds("systemctl", "--user", "disable", "--now", catalog.SearXNGUnit)
	if err := acct.Run("rm", "-f", "--", catalog.SearXNGUnitFile); err != nil {
		return err
	}
	if err := acct.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	u.OK("searxng is no longer on: stopped the search service")
	u.Line("Its account '%s' and image are left in place; 'userdel --remove %s' takes them away.", acct.Name, acct.Name)
	return nil
}

func (s *Stack) searxngStatus() {
	set := s.Cat.Settings
	acct, err := s.searxngAccount(false)
	installed := err == nil && acct.Exists(catalog.SearXNGUnitFile)
	if !s.Cat.RunsSearXNG() && !installed {
		return
	}
	u := s.UI
	u.Say("Web search")
	switch {
	case !s.Cat.RunsSearXNG():
		u.Warn("The search service is installed but no longer turned on; 'gabija apply' stops it")
	case !installed:
		u.Warn("Not installed (install it with 'gabija apply')")
	case searxngAnswers(set.SearXNGEndpoint()):
		u.OK("The search service is running (port %d, reachable from the box only)", set.SearXNGPort)
	default:
		u.Warn("The search service is not answering (start it with 'gabija apply')")
	}
}
