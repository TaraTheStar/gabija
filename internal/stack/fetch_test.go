// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaraTheStar/gabija/internal/release"
)

// standIn answers as GitHub does for one release of fintan.
func standIn(t *testing.T, tag string, ball []byte) *release.Client {
	t.Helper()
	name := "fintan_" + tag + "_linux_amd64.tar.gz"
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/repos/"+fintanRepo+"/releases/tags/"+tag, func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": []map[string]string{
			{"name": "fintan_" + tag + "_linux_arm64.tar.gz", "browser_download_url": srv.URL + "/wrong"},
			{"name": name, "browser_download_url": srv.URL + "/ball"},
			{"name": "checksums.txt", "browser_download_url": srv.URL + "/sums"},
		}})
	})
	mux.HandleFunc("/ball", func(w http.ResponseWriter, _ *http.Request) { w.Write(ball) })
	mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(ball), name)
	})
	return &release.Client{API: srv.URL, HTTP: srv.Client()}
}

// The archive is laid out as fintan's release workflow packs it: the example
// configuration beside the binary starts with the same name.
func TestFintanIsTakenOutOfItsRelease(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	const top = "fintan_v1.2.3_linux_amd64/"
	tw.WriteHeader(&tar.Header{Name: top, Mode: 0o755, Typeflag: tar.TypeDir})
	for _, f := range [][2]string{{"fintan.example.toml", "settings"}, {"fintan", "binary"}, {"README.md", "words"}} {
		tw.WriteHeader(&tar.Header{Name: top + f[0], Mode: 0o755, Size: int64(len(f[1])), Typeflag: tar.TypeReg})
		tw.Write([]byte(f[1]))
	}
	tw.Close()
	gz.Close()

	rc := standIn(t, "v1.2.3", buf.Bytes())
	binary, tag, err := fetchRelease(rc, fintanRepo, "v1.2.3", "", "fintan")
	if err != nil || string(binary) != "binary" || tag != "v1.2.3" {
		t.Errorf("fetched %q of %q: %v", binary, tag, err)
	}
	if _, _, err := fetchRelease(rc, fintanRepo, "v9.9.9", "", "fintan"); err == nil {
		t.Error("a release that does not exist was fetched")
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	if binary, _, err := fetchRelease(rc, fintanRepo, "v1.2.3", sum, "fintan"); err != nil || string(binary) != "binary" {
		t.Errorf("fetched %q pinned to its own archive: %v", binary, err)
	}
	if _, _, err := fetchRelease(rc, fintanRepo, "v1.2.3", strings.Repeat("0", 64), "fintan"); err == nil {
		t.Error("an archive that is not the pinned one was fetched")
	}
}

func TestWhichFintanABoxAsksFor(t *testing.T) {
	s := &Stack{Cat: testCatalog()}
	s.Cat.Settings.InstallFintan = true
	s.Cat.Settings.FintanVersion = "v1.2.3"
	if v, binary, err := s.wantedFintan(); v != "v1.2.3" || binary != nil || err != nil {
		t.Errorf("from a release: %q, %d bytes, %v", v, len(binary), err)
	}
	build := filepath.Join(t.TempDir(), "fintan")
	if err := os.WriteFile(build, []byte("mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Cat.Settings.FintanBinary = build
	if v, binary, err := s.wantedFintan(); v != fileVersion([]byte("mine")) || string(binary) != "mine" || err != nil {
		t.Errorf("a build must win over the release: %q, %q, %v", v, binary, err)
	}
	s.Cat.Settings.FintanBinary = build + ".gone"
	if _, _, err := s.wantedFintan(); err == nil {
		t.Error("a build that is not there was accepted")
	}
}

func TestANewerFintanIsNotReplacedByAnOlderRelease(t *testing.T) {
	s := &Stack{Cat: testCatalog()}
	for _, tc := range []struct {
		want, have string
		stays      bool
	}{
		{"v1.2.3", "v1.3.0", true},
		{"v1.3.0-rc.1", "v1.3.0", true},
		{"v1.3.0", "v1.2.3", false},
		{"v1.3.0", "v1.3.0", false},
		{"v1.3.0", "", false},
		// What was there is a build of the box's own, and the box has gone
		// back to releases.
		{"v1.2.3", fileVersion([]byte("mine")), false},
	} {
		if got := s.keepsNewerFintan(tc.want, tc.have); got != tc.stays {
			t.Errorf("wanted %q with %q in place: stays = %v", tc.want, tc.have, got)
		}
	}
	// A build the box names goes in whatever release was there.
	s.Cat.Settings.FintanBinary = "/opt/fintan/fintan"
	if s.keepsNewerFintan("v1.2.3", "v1.3.0") {
		t.Error("a release kept a build the box named from being installed")
	}
}
