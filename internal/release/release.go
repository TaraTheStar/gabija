// SPDX-License-Identifier: AGPL-3.0-or-later

// Package release downloads a program from a GitHub release: find the
// release, fetch the tarball for this platform, check it against the
// release's checksums, and pull the wanted files out of it.
package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
)

// Platform is the only one gabija runs on, and the suffix release tarballs
// for it carry.
const Platform = "linux_amd64.tar.gz"

// maxDownload bounds what is read into memory. Release tarballs are a few
// tens of megabytes; anything near this is not one.
const maxDownload = 512 << 20

type Client struct {
	// API is the GitHub API root; tests point it elsewhere.
	API  string
	HTTP *http.Client
	// Stall is how long a download may stand still; zero means a minute.
	Stall time.Duration
}

func NewClient() *Client {
	return &Client{
		API: "https://api.github.com",
		HTTP: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		}},
	}
}

// Release is one published release and where its files are.
type Release struct {
	Tag    string
	Assets map[string]string // file name -> download URL
}

// ErrNotFound means the repository has no such release.
var ErrNotFound = errors.New("release not found")

// Get looks up a release by tag, or the newest one for "latest".
func (c *Client) Get(repo, version string) (*Release, error) {
	url := c.API + "/repos/" + repo + "/releases/tags/" + version
	if version == "latest" {
		url = c.API + "/repos/" + repo + "/releases/latest"
	}
	body, err := c.get(url)
	if err != nil {
		return nil, fmt.Errorf("%s release %q: %w", repo, version, err)
	}
	var meta struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, fmt.Errorf("%s release %q: %w", repo, version, err)
	}
	if meta.TagName == "" {
		return nil, fmt.Errorf("%s release %q: %w", repo, version, ErrNotFound)
	}
	r := &Release{Tag: meta.TagName, Assets: map[string]string{}}
	for _, a := range meta.Assets {
		r.Assets[a.Name] = a.URL
	}
	return r, nil
}

func (c *Client) get(url string) ([]byte, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	// A connection that stops moving is given up on, however long a slow
	// one may take.
	stalled := time.AfterFunc(c.stall(), cancel)
	defer stalled.Stop()
	var body bytes.Buffer
	for {
		n, err := io.CopyN(&body, resp.Body, 64<<10)
		if body.Len() > maxDownload {
			return nil, fmt.Errorf("%s: larger than expected", url)
		}
		if err == io.EOF {
			return body.Bytes(), nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: the download stopped moving; run this again", url)
		}
		if err != nil {
			return nil, err
		}
		if n > 0 {
			stalled.Reset(c.stall())
		}
	}
}

func (c *Client) stall() time.Duration {
	if c.Stall > 0 {
		return c.Stall
	}
	return time.Minute
}

// checksums finds the release's list of checksums: checksums.txt, or the
// name goreleaser gives it, which has the program and version in front.
func (r *Release) checksums() string {
	if _, ok := r.Assets["checksums.txt"]; ok {
		return "checksums.txt"
	}
	for n := range r.Assets {
		if strings.HasSuffix(n, "_checksums.txt") {
			return n
		}
	}
	return ""
}

// Download fetches the release's tarball for this platform and checks it:
// against pinned, the hash it was pinned to, or with none against the
// checksums the release publishes. One it cannot check is an error: what is
// downloaded is run.
func (c *Client) Download(r *Release, pinned string) (tarball []byte, err error) {
	var name string
	for n := range r.Assets {
		if strings.HasSuffix(n, Platform) {
			name = n
			break
		}
	}
	if name == "" {
		return nil, fmt.Errorf("release %s has no %s build", r.Tag, strings.TrimSuffix(Platform, ".tar.gz"))
	}
	if pinned != "" {
		if tarball, err = c.get(r.Assets[name]); err != nil {
			return nil, err
		}
		got := sha256.Sum256(tarball)
		if !strings.EqualFold(pinned, hex.EncodeToString(got[:])) {
			return nil, fmt.Errorf("%s of %s is not the archive it was pinned to; not installing", name, r.Tag)
		}
		return tarball, nil
	}
	list := r.checksums()
	if list == "" {
		return nil, fmt.Errorf("release %s publishes no checksums to check it against; not installing", r.Tag)
	}
	sums, err := c.get(r.Assets[list])
	if err != nil {
		return nil, err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("%s of %s does not list %s", list, r.Tag, name)
	}
	tarball, err = c.get(r.Assets[name])
	if err != nil {
		return nil, err
	}
	got := sha256.Sum256(tarball)
	if !strings.EqualFold(want, hex.EncodeToString(got[:])) {
		return nil, fmt.Errorf("checksum mismatch for %s; not installing", name)
	}
	return tarball, nil
}

// Extract returns the named regular files from a gzipped tarball, matched by
// base name so it does not matter whether the tarball has a top directory.
// Every name must be present.
func Extract(tarball []byte, names ...string) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		base := path.Base(h.Name)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		for _, n := range names {
			if n != base {
				continue
			}
			if _, dup := out[n]; dup {
				return nil, fmt.Errorf("archive holds more than one %s", n)
			}
			data, err := io.ReadAll(io.LimitReader(tr, maxDownload+1))
			if err != nil {
				return nil, err
			}
			if len(data) > maxDownload {
				return nil, fmt.Errorf("%s in the archive is larger than expected", n)
			}
			out[n] = data
		}
	}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			return nil, fmt.Errorf("archive does not hold %s", n)
		}
	}
	return out, nil
}
