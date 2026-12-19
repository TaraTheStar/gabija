// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TaraTheStar/gabija/internal/catalog"
	"github.com/TaraTheStar/gabija/internal/sys"
	"github.com/TaraTheStar/gabija/internal/ui"
)

// Reach gives fintan a name of the household's own: a certificate for it
// and the name kept pointed at the home connection. The certificate is the
// one part gabija insists on; without it fintan cannot start under the
// name. The address is reported and left to converge.
//
// The router is not touched. Having it open a port on a program's request
// means leaving on the setting that lets any device in the house do the
// same, which is not something to ask a household to do; forwarding one
// port by hand is.

// Places that answer with the address a request came from. Households
// block different ones, so the first that answers is used, and ddclient is
// told the same one.
var addressServices = []string{
	"https://ipv4.icanhazip.com/",
	"https://checkip.dns.he.net/",
	"https://api.ipify.org/",
}

var ipv4RE = regexp.MustCompile(`\b(\d{1,3}\.){3}\d{1,3}\b`)

func timerActive(name string) bool {
	return sys.Succeeds("systemctl", "is-enabled", "--quiet", name+".timer")
}

// applyReach runs before fintan is configured, so that the certificate
// fintan is about to be pointed at is already there.
func (s *Stack) applyReach() error {
	set := s.Cat.Settings
	r := set.Reach
	if r == nil {
		return s.retireReach()
	}
	if !set.RunsFintan() {
		// A fintan that is no longer turned on goes on running under its name,
		// and needs its certificate renewed for as long as it does.
		return nil
	}
	u := s.UI
	u.Say("Reach")

	env, err := s.reachKeys()
	if err != nil {
		return err
	}
	if err := s.reachPickPort(r); err != nil {
		return err
	}
	// The certificate is handed to fintan's group, so the account comes
	// first.
	acct, err := s.fintanAccount(true)
	if err != nil {
		return err
	}
	group, err := sys.Output("id", "-gn", acct.Name)
	if err != nil {
		return err
	}

	if err := s.reachPrograms(); err != nil {
		return err
	}
	for _, dir := range []string{catalog.LegoDir, catalog.ReachCertOut, catalog.DdclientCache} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	files := catalog.ReachUnits()
	for path, content := range map[string]string{
		catalog.ReachCertScript:    s.Cat.ReachCert(group),
		catalog.ReachHookScript:    catalog.ReachHook(),
		catalog.ReachAddressScript: s.Cat.ReachAddress(),
	} {
		if _, err := replaceIfChanged(path, []byte(content), 0o755); err != nil {
			return err
		}
	}
	changed := false
	for path, content := range files {
		wrote, err := replaceIfChanged(path, []byte(content), 0o644)
		if err != nil {
			return err
		}
		changed = changed || wrote
	}
	if changed {
		if err := sys.Run("systemctl", "daemon-reload"); err != nil {
			return err
		}
	}

	if err := s.reachCertificate(r); err != nil {
		return err
	}
	if _, err := sys.Output("systemctl", "enable", "--now", catalog.ReachCertUnit+".timer"); err != nil {
		return err
	}

	s.outside = s.reachAddress(r, env)
	return nil
}

// reachPickPort settles the port for a box whose settings name none. It is
// picked once and written beside the settings: the port is part of the
// address people keep.
func (s *Stack) reachPickPort(r *catalog.Reach) error {
	if r.Port != 0 {
		return nil
	}
	for i := 0; i < 50; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(22000))
		if err != nil {
			return err
		}
		// High enough to be nobody's usual port, and below the range the
		// box takes its own outgoing ports from.
		port := 10240 + int(n.Int64())
		l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err != nil {
			continue
		}
		l.Close()
		if err := sys.ReplaceFile(s.Cat.ReachPortFile(), []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil {
			return err
		}
		r.Port = port
		s.UI.OK("Picked port %d for fintan; it is part of the address and is kept in %s", port, s.Cat.ReachPortFile())
		return nil
	}
	return errors.New("could not find a free port for fintan; set one as port under [reach]")
}

func replaceIfChanged(path string, data []byte, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm() == mode {
			return false, nil
		}
	}
	return true, sys.ReplaceFile(path, data, mode)
}

// reachKeys reads the DNS host's keys. They can set any record in the
// household's domain, so the file is root's alone and gabija makes it so.
func (s *Stack) reachKeys() (map[string]string, error) {
	r, path := s.Cat.Settings.Reach, s.Cat.ReachEnvFile()
	example := func() string {
		var b strings.Builder
		for _, k := range r.ReachKeyNames() {
			fmt.Fprintf(&b, "\n        %s=...", k)
		}
		return b.String()
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("[reach] needs the keys %s gives for its API. Write them in %s, one to a line:%s\n    then run this again", r.DNS, path, example())
	}
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, err
		}
		s.UI.Warn("%s was readable by others; it is now root's alone", path)
	}
	env := catalog.ParseEnv(string(raw))
	if err := r.CheckKeys(env); err != nil {
		return nil, fmt.Errorf("%s: %w. It needs:%s", path, err, example())
	}
	return env, nil
}

// reachPrograms brings the two container images onto the box, into root's
// own store.
func (s *Stack) reachPrograms() error {
	set := s.Cat.Settings
	for _, img := range []string{set.LegoImage, set.DdclientImage} {
		if sys.Succeeds("podman", "image", "exists", img) {
			continue
		}
		s.UI.Warn("Pulling %s", img)
		if err := sys.Run("podman", "pull", img); err != nil {
			return err
		}
	}
	return nil
}

// certDue is how near its end a certificate is before status says that
// renewing it has gone wrong. lego renews with about a third of its life
// left, so one this close has been tried many times over. fintan warns its
// people at the same point.
const certDue = 14 * 24 * time.Hour

// daysLeft says a time in whole days, as a person would count them.
func daysLeft(left time.Duration) string {
	switch n := int(left.Hours() / 24); n {
	case 0:
		return "less than a day"
	case 1:
		return "1 day"
	default:
		return fmt.Sprintf("%d days", n)
	}
}

// certCovers reports whether the certificate file is for the name and
// until when.
func certCovers(path, name string, now time.Time) (time.Time, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	return certInCovers(raw, name, now)
}

func certInCovers(raw []byte, name string, now time.Time) (time.Time, bool) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return time.Time{}, false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.VerifyHostname(name) != nil || !now.Before(cert.NotAfter) {
		return time.Time{}, false
	}
	return cert.NotAfter, true
}

// reachCertificate obtains the certificate, or renews it when it is due.
// The proof is a record set in the domain, so nothing has to be reachable
// from outside yet.
func (s *Stack) reachCertificate(r *catalog.Reach) error {
	u := s.UI
	held, holds := certCovers(catalog.FintanCertFile, r.Name, time.Now())
	if !holds {
		u.Warn("Asking for a certificate for %s. The proof is a record in the domain, which takes a few minutes to be seen", r.Name)
	}
	// Renewal waits a random while so that boxes do not all ask at once;
	// with somebody watching there is no call for it.
	if err := sys.Run(catalog.ReachCertScript, "--no-random-sleep"); err != nil && holds {
		u.Warn("Could not check the certificate for %s: lego's own words are above. The one in place is good until %s, and the daily timer goes on trying", r.Name, held.Format("2 January 2006"))
		return nil
	} else if err != nil {
		return fmt.Errorf("no certificate for %s: lego's own words are above. The usual causes are keys that are wrong, API access not switched on for the domain at %s, or an _acme-challenge record left there by a run that was stopped, which is to be deleted by hand", r.Name, r.DNS)
	}
	until, ok := certCovers(catalog.FintanCertFile, r.Name, time.Now())
	if !ok {
		// lego holds a certificate it sees no need to renew, and fintan's
		// copy is missing or is for another name: have it issued again so
		// that it is put in place.
		if err := sys.Run(catalog.ReachCertScript, "--no-random-sleep", "--renew-force"); err != nil {
			return fmt.Errorf("no certificate for %s: lego's own words are above", r.Name)
		}
		if until, ok = certCovers(catalog.FintanCertFile, r.Name, time.Now()); !ok {
			return fmt.Errorf("lego finished, but %s holds no certificate for %s", catalog.FintanCertFile, r.Name)
		}
	}
	u.OK("Certificate for %s, good until %s; renewed by a daily timer", r.Name, until.Format("2 January 2006"))
	return nil
}

// seenFromOutside asks the address services which address this
// connection's requests come from.
func seenFromOutside() (service, address string) {
	// IPv4 only: the record gabija keeps is an A record.
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", addr)
		},
	}}
	for _, svc := range addressServices {
		resp, err := client.Get(svc)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if ip := ipv4RE.FindString(string(body)); resp.StatusCode == http.StatusOK && ip != "" {
			return svc, ip
		}
	}
	return "", ""
}

// reachAddress keeps the name pointed at the home connection. It returns
// the address the internet sees, or "" when that could not be learned.
func (s *Stack) reachAddress(r *catalog.Reach, env map[string]string) string {
	u := s.UI
	timer := catalog.ReachAddressUnit + ".timer"
	service, outside := seenFromOutside()
	if service == "" {
		u.Warn("Could not learn this connection's outside address (none of the services asked would answer), so the name is not being kept up to date")
		return ""
	}
	if _, err := replaceIfChanged(catalog.DdclientConf, []byte(s.Cat.Ddclient(env, service)), 0o600); err != nil {
		u.Warn("%v", err)
		return outside
	}
	lookup := addressRecords[r.DNS]
	if lookup != nil {
		held, err := lookup(addressAPI[r.DNS], r, env, outside)
		switch {
		case err != nil:
			u.Warn("Could not look at %s's address record at %s: %v", r.Name, r.DNS, err)
		case held == "":
			u.OK("Made the address record for %s at %s", r.Name, r.DNS)
		}
	}
	// One run in the open, so that what the DNS host says is seen now and
	// not left in a log.
	out, _ := exec.Command(catalog.ReachAddressScript, "--force").CombinedOutput()
	if _, err := sys.Output("systemctl", "enable", "--now", timer); err != nil {
		u.Warn("%v", err)
	}
	report := strings.TrimSpace(string(out))
	failed := strings.Contains(report, "FAILED") || strings.Contains(report, "WARNING") || strings.Contains(report, "Error")
	// ddclient saying nothing is not ddclient having done something, so
	// the record is read back.
	if lookup != nil && !failed {
		if held, err := lookup(addressAPI[r.DNS], r, env, outside); err == nil && held != outside {
			failed = true
			report = strings.TrimSpace(report + "\nthe record still holds " + held)
		}
	}
	if failed {
		u.Warn("The address record for %s could not be set to %s:", r.Name, outside)
		for _, line := range strings.Split(report, "\n") {
			u.Line("%s", line)
		}
		return outside
	}
	u.OK("%s points at %s; checked every 5 minutes", r.Name, outside)
	return outside
}

// lanAddress is the address this box has on the home network: the one its
// traffic to the internet leaves from. Nothing is sent to find it.
func lanAddress() string {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	host, _, _ := net.SplitHostPort(conn.LocalAddr().String())
	return host
}

// reachSummary says whether the box answers at its outside address, and
// what to do in the router when it does not. The address is dialled
// directly and not looked up by name: a resolver may still hold an old
// answer, and an old answer that happens to be this box would pass for the
// real thing. The check is made from inside the house, where some routers
// will not turn a request for their own outside address back in, so a
// failure here settles nothing.
func (s *Stack) reachSummary() {
	set := s.Cat.Settings
	r := set.Reach
	if r == nil || !set.RunsFintan() {
		return
	}
	u := s.UI
	port := strconv.Itoa(r.Port)
	forward := func() {
		here := lanAddress()
		if here == "" {
			here = "this box"
		}
		u.Line("In the router's settings, forward TCP port %s to %s, port %s.", port, here, port)
		u.Line("A router that keeps its firewall rules apart from its forwards also needs")
		u.Line("a rule letting that traffic in. Nothing else has to be opened.")
	}
	if s.outside == "" {
		u.Line("fintan is to be reached at %s. Whether it can be was not checked: this", r.Origin())
		u.Line("connection's outside address is not known. If it is not done yet:")
		forward()
		fmt.Fprintln(u.Out)
		return
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 6 * time.Second}, "tcp4", net.JoinHostPort(s.outside, port), &tls.Config{ServerName: r.Name})
	if err == nil {
		conn.Close()
		u.Line("%s answers at this connection's outside address, with a", r.Origin())
		u.Line("certificate browsers accept. To be sure of it from outside, open it on a")
		u.Line("phone with its wifi off.")
		fmt.Fprintln(u.Out)
		return
	}
	u.Line("%s did not answer when tried from here (%v).", r.Origin(), shortErr(err))
	u.Line("If the router has not been told yet, that is why:")
	forward()
	u.Line("If it has, the router may not be turning requests from inside the house")
	u.Line("back in, which is a setting of its own (hairpin or reflection). Open the")
	u.Line("address on a phone with its wifi off, which is the real test.")
	fmt.Fprintln(u.Out)
}

func certStatus(u *ui.UI, path, name string, now time.Time) {
	until, ok := certCovers(path, name, now)
	switch left := until.Sub(now); {
	case !ok:
		u.Warn("No certificate for %s that is still good (get one with 'gabija apply')", name)
	case left < certDue:
		u.Warn("The certificate for %s is good only until %s (%s left) and should have been renewed by now", name, until.Format("2 January 2006"), daysLeft(left))
		u.Line("Renew it with 'gabija apply'. Why it was not: sudo journalctl -u %s -n 50", catalog.ReachCertUnit)
	default:
		u.OK("Certificate for %s, good until %s", name, until.Format("2 January 2006"))
	}
}

func (s *Stack) reachStatus() {
	set := s.Cat.Settings
	r := set.Reach
	if r == nil || !set.RunsFintan() {
		return
	}
	u := s.UI
	u.Say("Reach")
	certStatus(u, catalog.FintanCertFile, r.Name, time.Now())
	if timerActive(catalog.ReachCertUnit) {
		u.OK("Renewal is checked daily")
	} else {
		u.Warn("The renewal timer is off; run 'gabija apply'")
	}
	if timerActive(catalog.ReachAddressUnit) {
		u.OK("The name's address is checked every 5 minutes")
	} else {
		u.Warn("The address timer is off, so the name will not follow the connection's address; run 'gabija apply'")
	}
	u.Line("   The router is to forward TCP port %d to this box; gabija does not touch the router", r.Port)
}

func shortErr(err error) string {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err.Error()
	}
	return err.Error()
}

// retireReach takes away what reach set up, for a box whose [reach] was
// removed: the timers and the address updates. The rule in the router is
// the household's to remove. The
// certificate and lego's store are left; they are no use to anyone else
// and a box that gets its name back needs no new certificate.
func (s *Stack) retireReach() error {
	certTimer := filepath.Join("/etc/systemd/system", catalog.ReachCertUnit+".timer")
	if _, err := os.Stat(certTimer); err != nil {
		return nil
	}
	u := s.UI
	u.Say("Reach")
	paths := []string{catalog.ReachCertScript, catalog.ReachHookScript, catalog.ReachAddressScript, catalog.DdclientConf}
	for p := range catalog.ReachUnits() {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, unit := range []string{catalog.ReachCertUnit, catalog.ReachAddressUnit} {
		sys.Succeeds("systemctl", "disable", "--now", unit+".timer")
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := sys.Run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	u.OK("[reach] is no longer set: stopped renewing the certificate and updating the address")
	u.Line("The rule forwarding fintan's port can now be taken out of the router.")
	return nil
}
