// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"embed"
	"io/fs"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
)

// embeddedAssets holds the Driver binary when the build copies one into assets, and
// only a placeholder otherwise.
//
//go:embed all:assets
var embeddedAssets embed.FS

var defaultFS = lo.Must(fs.Sub(embeddedAssets, "assets"))

// holdsBinary returns false when fsys holds no Driver binary for this platform. It
// returns true on any other failure, so that the read of the binary reports it.
func holdsBinary(fsys fs.FS) bool {
	_, err := fs.Stat(fsys, driverName)
	return !errors.Is(err, fs.ErrNotExist)
}
