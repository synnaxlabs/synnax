// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
)

// CreatePrivateDir creates the folder at path and its missing parents. Only the user of
// this process can open the folder at path or the files that it holds. On Windows,
// SYSTEM and the local Administrators group can too. CreatePrivateDir does not change a
// folder that exists, and fails if a file is at path.
func CreatePrivateDir(path string) error {
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	err := mkdirPrivate(path)
	if errors.Is(err, os.ErrExist) {
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return nil
		}
	}
	return err
}
