// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package console

import (
	"embed"
	"io/fs"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
)

// embeddedAssets holds the web Console when the build copies it into dist, and only a
// placeholder otherwise.
//
//go:embed all:dist
var embeddedAssets embed.FS

// embeddedUpdate holds the desktop Console update when the build copies it into
// update, and only a placeholder otherwise.
//
//go:embed all:update
var embeddedUpdate embed.FS

var (
	defaultFS       = lo.Must(fs.Sub(embeddedAssets, "dist"))
	defaultUpdateFS = lo.Must(fs.Sub(embeddedUpdate, "update"))
)

// holdsAssets returns false when fsys holds no web Console. It returns true on any
// other failure, so that serving the Console reports it.
func holdsAssets(fsys fs.FS) bool {
	_, err := fs.Stat(fsys, "index.html")
	return !errors.Is(err, fs.ErrNotExist)
}
