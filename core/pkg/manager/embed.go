// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package manager

import (
	"embed"
	"io/fs"

	"github.com/samber/lo"
)

// embeddedAssets holds the archive of the tool when the build copies one into assets,
// and only a placeholder otherwise.
//
//go:embed all:assets
var embeddedAssets embed.FS

var defaultFS = lo.Must(fs.Sub(embeddedAssets, "assets"))
