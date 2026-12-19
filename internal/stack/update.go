// SPDX-License-Identifier: AGPL-3.0-or-later

package stack

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/TaraTheStar/gabija/internal/release"
	"github.com/TaraTheStar/gabija/internal/sys"
	"github.com/TaraTheStar/gabija/internal/ui"
)

const selfRepo = "TaraTheStar/gabija"

// SelfUpdate replaces the running binary with the latest release when that
// is newer, and returns the path to run for the rest of the update. A
// release is never put in the place of a newer one: the channel it carries
// names an older fintan, and a fintan that has started once may have changed
// how its data is stored.
//
// The channel is built into the binary, so this one step brings both the
// tool and its recommendations up to date, and the caller must hand over to
// the new binary so that the new code does the applying.
func SelfUpdate(u *ui.UI, rc *release.Client, version string) (path string, updated bool, err error) {
	u.Say("gabija")

	path, err = os.Executable()
	if err != nil {
		return "", false, err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", false, err
	}
	if !release.IsRelease(version) {
		return "", false, errors.New("this is a development build, so there is no release to compare with. Use 'gabija apply'")
	}

	if err := needGitHub(); err != nil {
		return "", false, err
	}
	rel, err := rc.Get(selfRepo, "latest")
	if err != nil {
		return "", false, err
	}
	if rel.Tag == version {
		u.OK("Already the latest release (%s)", version)
		return path, false, nil
	}
	if !release.Older(version, rel.Tag) {
		u.OK("This is %s, and the latest release is %s, which is not newer; left as it is", version, rel.Tag)
		return path, false, nil
	}

	tarball, err := rc.Download(rel, "")
	if err != nil {
		return "", false, err
	}
	files, err := release.Extract(tarball, "gabija")
	if err != nil {
		return "", false, err
	}
	if err := sys.ReplaceFile(path, files["gabija"], 0o755); err != nil {
		return "", false, err
	}
	u.OK("Updated %s: %s -> %s", path, version, rel.Tag)
	return path, true, nil
}
