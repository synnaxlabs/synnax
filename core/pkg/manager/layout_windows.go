// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package manager

import (
	"path/filepath"

	"github.com/synnaxlabs/synnax/pkg/version"
)

const (
	programPath = "synnax-manager.exe"
	versionPath = "version"
)

// parts are the files and folders at the top of the archive, in the order in which they
// move. The version comes last, because an open tool reads it.
var parts = [...]string{programPath, versionPath}

// System returns the tool of this computer. serviceDir is the folder of the binary of
// the Core service.
func System(serviceDir string) Tool {
	return Tool{
		FS:      defaultFS,
		Dir:     filepath.Join(serviceDir, "Manager"),
		Staging: filepath.Join(serviceDir, "Manager.new"),
	}
}

// firstVersion is older than each candidate of 0.63.0, the first version of the Core
// that has the tool.
const firstVersion = "0.63.0-0"

// InVersion reports whether Core version v has the tool.
func InVersion(v string) bool {
	return version.IsDev(v) || version.Compare(v, firstVersion) >= 0
}
