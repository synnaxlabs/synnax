// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security

import (
	"bytes"
	"io/fs"
	"os"

	"github.com/synnaxlabs/x/errors"
)

// SystemFIPS reports whether the operating system runs in FIPS mode.
func SystemFIPS() (bool, error) {
	b, err := os.ReadFile("/proc/sys/crypto/fips_enabled")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return bytes.Equal(bytes.TrimSpace(b), []byte("1")), err
}
