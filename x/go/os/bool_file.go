// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package os

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
)

// ReadBoolFile reports whether the file at path holds 1, such as a Linux kernel switch
// under /proc. A missing file reads as false.
func ReadBoolFile(path string) (bool, error) {
	b, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return bytes.Equal(bytes.TrimSpace(b), []byte("1")), err
}
