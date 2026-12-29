// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package start

import (
	"os"
	"slices"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"golang.org/x/sys/unix"
)

// DisablePermissionBits stops the process from giving other users any permission on the
// files that it creates. It does nothing on Windows.
func DisablePermissionBits() {
	mask := unix.Umask(0)
	mask |= int(fs.OtherRWX)
	unix.Umask(mask)
}

// RestrictConfigDir does nothing, because the installation of the service sets the
// access to its folders.
func RestrictConfigDir(alamos.Instrumentation, string) {}

func restrictDataDir(CoreConfig) {}

// restartProcess starts this program again in this process, with the same arguments and
// with the environment variable key set to value. It returns only an error.
func restartProcess(key, value string) error {
	path, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "failed to find the program of the Core")
	}
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, key+"=")
	})
	return errors.Wrapf(
		unix.Exec(path, os.Args, append(env, key+"="+value)),
		"failed to start %s again",
		path,
	)
}
