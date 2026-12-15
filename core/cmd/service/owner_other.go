// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix && !linux

package service

import (
	"os"
	"syscall"

	"github.com/synnaxlabs/x/errors"
)

// become makes o the effective user and group of the process, and gives it the groups
// of o. The real user stays root, as these systems change the saved user with the real
// one, and back needs a saved user of root to make the process root again. A process
// that it starts then keeps root as its real user.
func (o owner) become() (back func() error, err error) {
	gid := os.Getegid()
	groups, err := syscall.Getgroups()
	if err != nil {
		return nil, err
	}
	// Only root can set the groups, so the user changes last, and back first.
	if err = syscall.Setgroups(o.groups); err != nil {
		return nil, errors.Wrapf(err, "failed to take the groups of %s", o.name)
	}
	back = func() error {
		return errors.Wrap(
			errors.Join(
				syscall.Seteuid(0),
				syscall.Setegid(gid),
				syscall.Setgroups(groups),
			),
			"failed to run as root again",
		)
	}
	if err = syscall.Setegid(o.gid); err != nil {
		return nil, errors.Join(
			errors.Wrapf(err, "failed to take the group of %s", o.name),
			back(),
		)
	}
	if err = syscall.Seteuid(o.uid); err != nil {
		return nil, errors.Join(
			errors.Wrapf(err, "failed to run as %s", o.name),
			back(),
		)
	}
	return back, nil
}
