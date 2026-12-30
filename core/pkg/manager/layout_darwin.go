// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package manager

import "path/filepath"

const (
	bundle      = "Synnax Core Manager.app"
	programPath = bundle + "/Contents/MacOS/synnax-manager"
	versionPath = bundle + "/Contents/Resources/version"
)

// parts are the files and folders at the top of the archive.
var parts = [...]string{bundle}

// System returns the tool of this computer. serviceDir is the folder of the Core
// service, which only root can change.
func System(serviceDir string) Tool {
	return Tool{
		FS:      defaultFS,
		Dir:     "/Applications",
		Staging: filepath.Join(serviceDir, "manager"),
	}
}
