// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package service

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// become makes o the real and effective user and group of the process, and gives it the
// groups of o, so a process that it starts runs as o too. The saved user stays root,
// which lets back make the process root again with the ids it had. Each change applies
// to all threads of the process. become returns an error, and changes no id, when a
// thread of the process holds an ambient capability.
func (o owner) become() (back func() error, err error) {
	if err = o.checkAmbient(); err != nil {
		return nil, err
	}
	ruid, euid, suid := unix.Getresuid()
	rgid, egid, sgid := unix.Getresgid()
	groups, err := syscall.Getgroups()
	if err != nil {
		return nil, err
	}
	// Each change goes through syscall, as unix.Setgroups changes only one thread. Only
	// root can set the groups and the group, so the user changes last, and back takes
	// root from the saved user first.
	if err = syscall.Setgroups(o.groups); err != nil {
		return nil, errors.Wrapf(err, "failed to take the groups of %s", o.name)
	}
	back = func() error {
		return errors.Wrap(
			errors.Join(
				syscall.Seteuid(0),
				syscall.Setresuid(ruid, euid, suid),
				syscall.Setresgid(rgid, egid, sgid),
				syscall.Setgroups(groups),
			),
			"failed to run as root again",
		)
	}
	if err = syscall.Setresgid(o.gid, o.gid, 0); err != nil {
		return nil, errors.Join(
			errors.Wrapf(err, "failed to take the group of %s", o.name),
			back(),
		)
	}
	if err = syscall.Setresuid(o.uid, o.uid, 0); err != nil {
		return nil, errors.Join(
			errors.Wrapf(err, "failed to run as %s", o.name),
			back(),
		)
	}
	return back, nil
}

// checkAmbient returns an error when a thread of the process holds an ambient
// capability. A process that a thread starts keeps the ambient capabilities of the
// thread while the saved user is root, also when it runs as o.
func (o owner) checkAmbient() error {
	const threadsDir = "/proc/self/task"
	threads, err := os.ReadDir(threadsDir)
	if err != nil {
		return errors.Wrap(err, "failed to read the threads of the process")
	}
	for _, thread := range threads {
		status, err := os.ReadFile(filepath.Join(threadsDir, thread.Name(), "status"))
		// A thread that ends after the listing has no status to read.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			return errors.Wrap(err, "failed to read the capabilities of the process")
		}
		for line := range strings.Lines(string(status)) {
			value, ok := strings.CutPrefix(line, "CapAmb:")
			if !ok {
				continue
			}
			ambient, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			if err != nil {
				return errors.Wrap(err, "failed to read the ambient capabilities")
			}
			if ambient != 0 {
				return errors.Newf(
					"the command holds ambient capabilities, which a process that it "+
						"starts as %s would keep. Run it with no ambient capabilities",
					o.name,
				)
			}
		}
	}
	return nil
}
