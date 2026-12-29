// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older

import (
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// Interrupt asks the Core in the process to stop, as Ctrl+C in its window does. It
// returns nil for a process that is gone, and an error that says what to do when the
// Core belongs to another user.
func Interrupt(process uint32) error {
	err := unix.Kill(int(process), unix.SIGINT)
	switch {
	case errors.Is(err, unix.ESRCH):
		// The Core stopped by itself.
		return nil
	case errors.Is(err, unix.EPERM):
		return errors.New(
			"another user or sudo started the older Core. Press Ctrl+C in its window " +
				"to stop it, and try again",
		)
	default:
		return errors.Wrap(err, "failed to stop the older Core")
	}
}
