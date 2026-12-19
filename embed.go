// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gabija carries the channel: the recommended engines, models and
// settings. It is built into the binary so that a release is the tool and its
// recommendations together, and a tool change that a new model file depends
// on can never arrive without it.
package gabija

import (
	"embed"
	"io/fs"
)

//go:embed channel
var embedded embed.FS

// Channel returns the built-in channel, rooted at its own directory.
func Channel() fs.FS {
	sub, err := fs.Sub(embedded, "channel")
	if err != nil {
		panic(err) // the directory is embedded above; this cannot fail
	}
	return sub
}
