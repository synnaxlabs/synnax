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
// thread of the process holds an ambient capability. It makes the process root again
// and returns an error when a thread keeps an effective capability as o.
func (o owner) become() (back func() error, err error) {
	ambient, err := threadCapabilities("CapAmb")
	if err != nil {
		return nil, err
	}
	if ambient != 0 {
		return nil, errors.Newf(
			"the command holds ambient capabilities, which a process that it starts as "+
				"%s would keep. Run it with no ambient capabilities",
			o.name,
		)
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
	effective, err := threadCapabilities("CapEff")
	if err == nil && effective != 0 {
		err = errors.Newf(
			"the command keeps capabilities when it runs as %s. Run it without the "+
				"no-setuid-fixup secure bit",
			o.name,
		)
	}
	if err != nil {
		return nil, errors.Join(err, back())
	}
	return back, nil
}

// threadCapabilities returns each capability that a thread of the process holds in the
// set name, such as CapEff.
func threadCapabilities(name string) (uint64, error) {
	const threadsDir = "/proc/self/task"
	threads, err := os.ReadDir(threadsDir)
	if err != nil {
		return 0, errors.Wrap(err, "failed to read the threads of the process")
	}
	var caps uint64
	for _, thread := range threads {
		status, err := os.ReadFile(filepath.Join(threadsDir, thread.Name(), "status"))
		// A thread that ends after the listing has no status to read.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			return 0, errors.Wrap(err, "failed to read the capabilities of the process")
		}
		for line := range strings.Lines(string(status)) {
			value, ok := strings.CutPrefix(line, name+":")
			if !ok {
				continue
			}
			set, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			if err != nil {
				return 0, errors.Wrapf(
					err,
					"failed to read the capabilities in %s",
					name,
				)
			}
			caps |= set
		}
	}
	return caps, nil
}
