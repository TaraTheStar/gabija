// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaraTheStar/gabija/internal/ui"
)

// Status is where somebody looks to see that all is well, so a renewal
// that has stopped happening shows there while there is time to mend it.
func TestStatusWarnsOfACertificateNotRenewed(t *testing.T) {
	const name = "box.example.org"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Date(2030, 3, 14, 12, 0, 0, 0, time.UTC)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: until.AddDate(0, 0, -90), NotAfter: until}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fullchain.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	const day = 24 * time.Hour
	for _, c := range []struct {
		left       time.Duration
		path, name string
		want       string
		warns      bool
	}{
		{80 * day, path, name, "good until 14 March 2030", false},
		{14 * day, path, name, "good until 14 March 2030", false},
		{14*day - time.Second, path, name, "(13 days left)", true},
		{day, path, name, "(1 day left)", true},
		{time.Hour, path, name, "(less than a day left)", true},
		{0, path, name, "No certificate", true},
		{-day, path, name, "No certificate", true},
		{80 * day, path, "other.example.org", "No certificate", true},
		{80 * day, path + ".gone", name, "No certificate", true},
	} {
		var out bytes.Buffer
		certStatus(&ui.UI{Out: &out}, c.path, c.name, until.Add(-c.left))
		got := out.String()
		if !strings.Contains(got, c.want) || strings.Contains(got, "gabija apply") != c.warns {
			t.Errorf("%v left, for %s: %q, want %q and warning %v", c.left, c.name, got, c.want, c.warns)
		}
	}
}
