// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// serve stands in for GitHub: one release of example/tool, with or without a
// checksums file, whose listed sum is sums[name] when given.
func serve(t *testing.T, ball []byte, checksums string) *Client {
	return serveAs(t, ball, "checksums.txt", checksums)
}

func serveAs(t *testing.T, ball []byte, list, checksums string) *Client {
	t.Helper()
	const name = "tool_v2_linux_amd64.tar.gz"
	mux := http.NewServeMux()
	var srv *httptest.Server
	release := func(w http.ResponseWriter, _ *http.Request) {
		assets := []map[string]string{
			{"name": name, "browser_download_url": srv.URL + "/dl/" + name},
			{"name": "tool_v2_linux_arm64.tar.gz", "browser_download_url": srv.URL + "/dl/wrong"},
		}
		if checksums != "" {
			assets = append(assets, map[string]string{"name": list, "browser_download_url": srv.URL + "/dl/" + list})
		}
		json.NewEncoder(w).Encode(map[string]any{"tag_name": "v2", "assets": assets})
	}
	mux.HandleFunc("/repos/example/tool/releases/latest", release)
	mux.HandleFunc("/repos/example/tool/releases/tags/v2", release)
	mux.HandleFunc("/dl/"+name, func(w http.ResponseWriter, _ *http.Request) { w.Write(ball) })
	mux.HandleFunc("/dl/"+list, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, checksums) })
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Client{API: srv.URL, HTTP: srv.Client()}
}

func TestDownloadVerified(t *testing.T) {
	ball := tarball(t, map[string]string{"tool_v2_linux_amd64/tool": "binary", "tool_v2_linux_amd64/README.md": "x"})
	sum := fmt.Sprintf("%x", sha256.Sum256(ball))
	sums := "0000  tool_v2_linux_arm64.tar.gz\n" + sum + "  tool_v2_linux_amd64.tar.gz\n"

	for version, list := range map[string]string{"latest": "checksums.txt", "v2": "tool_2_checksums.txt"} {
		c := serveAs(t, ball, list, sums)
		rel, err := c.Get("example/tool", version)
		if err != nil {
			t.Fatal(err)
		}
		if rel.Tag != "v2" {
			t.Errorf("tag = %s", rel.Tag)
		}
		got, err := c.Download(rel, "")
		if err != nil {
			t.Fatalf("download: %v", err)
		}
		files, err := Extract(got, "tool")
		if err != nil || string(files["tool"]) != "binary" {
			t.Errorf("extract: %q %v", files["tool"], err)
		}
	}
}

func TestDownloadRefused(t *testing.T) {
	ball := tarball(t, map[string]string{"tool": "binary"})

	c := serve(t, ball, strings.Repeat("0", 64)+"  tool_v2_linux_amd64.tar.gz\n")
	rel, _ := c.Get("example/tool", "latest")
	if _, err := c.Download(rel, ""); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Errorf("a wrong checksum must be refused, got %v", err)
	}

	c = serve(t, ball, "abcd  something-else.tar.gz\n")
	rel, _ = c.Get("example/tool", "latest")
	if _, err := c.Download(rel, ""); err == nil {
		t.Error("a checksums file that does not list the tarball must be refused")
	}

	c = serve(t, ball, "")
	rel, _ = c.Get("example/tool", "latest")
	if _, err := c.Download(rel, ""); err == nil || !strings.Contains(err.Error(), "no checksums") {
		t.Errorf("a release with no checksums must be refused, got %v", err)
	}

	if _, err := c.Get("example/tool", "v9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing release: %v", err)
	}
}

// A pinned hash is all an archive is checked against: what the release lists
// beside it, or whether it lists anything, does not come into it.
func TestDownloadPinned(t *testing.T) {
	ball := tarball(t, map[string]string{"tool": "binary"})
	sum := fmt.Sprintf("%x", sha256.Sum256(ball))
	for name, listed := range map[string]string{
		"no checksums":            "",
		"checksums that disagree": strings.Repeat("0", 64) + "  tool_v2_linux_amd64.tar.gz\n",
	} {
		c := serve(t, ball, listed)
		rel, _ := c.Get("example/tool", "v2")
		if got, err := c.Download(rel, sum); err != nil || !bytes.Equal(got, ball) {
			t.Errorf("%s: the pinned archive was refused: %v", name, err)
		}
		if _, err := c.Download(rel, strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "pinned") {
			t.Errorf("%s: an archive that is not the pinned one must be refused, got %v", name, err)
		}
	}
}

func TestExtract(t *testing.T) {
	if _, err := Extract(tarball(t, map[string]string{"other": "x"}), "tool"); err == nil {
		t.Error("a tarball without the file must be refused")
	}
	if _, err := Extract(tarball(t, map[string]string{"a/tool": "x", "b/tool": "y"}), "tool"); err == nil {
		t.Error("a tarball with the file twice must be refused")
	}
	if _, err := Extract([]byte("not gzip"), "tool"); err == nil {
		t.Error("garbage must be refused")
	}
}

// A slow download is waited for and one that has stopped is not.
func TestAStalledDownloadIsGivenUp(t *testing.T) {
	gone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 6 {
			w.Write(make([]byte, 64<<10))
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
		if r.URL.Path == "/stalls" {
			w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			<-gone
		}
	}))
	defer srv.Close()
	defer close(gone)
	c := &Client{HTTP: srv.Client(), Stall: 200 * time.Millisecond}
	if got, err := c.get(srv.URL + "/slow"); err != nil || len(got) != 6*64<<10 {
		t.Errorf("a slow one: %d bytes, %v", len(got), err)
	}
	if _, err := c.get(srv.URL + "/stalls"); err == nil || !strings.Contains(err.Error(), "stopped moving") {
		t.Errorf("a stalled one: %v", err)
	}
}
