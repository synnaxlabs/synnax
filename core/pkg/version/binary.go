// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package version

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// binaryTimeout is how long a Core binary can take to print its version.
const binaryTimeout = 30 * time.Second

// OfBinary returns the version of the Core binary at path, which it runs. It returns an
// error when the binary does not run on this computer or prints no Core version.
func OfBinary(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, binaryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", errors.Wrapf(err, "failed to run %s", path)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[0] != "Synnax" ||
		(!Valid(fields[1]) && !IsDev(fields[1])) {
		return "", errors.Newf(`"%s" printed no Core version`, path)
	}
	return fields[1], nil
}
