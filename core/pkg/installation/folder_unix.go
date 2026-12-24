// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package installation

import (
	"os"
	"runtime"
)

// StateDir returns the state folder of the Core that runs as a service on this
// computer. It is empty on Linux, where systemd keeps the state of the service.
func StateDir() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/synnax-core/state"
	}
	return ""
}

// secureDir creates the state folder at dir if it does not exist. All users can read
// the folder, and only the user of this process can write to it.
func secureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The permission mask of the Core removes the access of other users.
	return os.Chmod(dir, 0o755)
}

// trusted returns true, because only root can create the state folder.
func trusted(string, bool) (bool, error) { return true, nil }

func removeForeign(string) error { return nil }
