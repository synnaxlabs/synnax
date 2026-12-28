// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm

import (
	"os/exec"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// Detach starts program with args as a process of its own, which goes on after this
// process ends. It returns the ID of that process once the program starts.
func Detach(program string, args ...string) (uint32, error) {
	cmd := exec.Command(program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return 0, errors.Wrapf(err, "failed to start %s", program)
	}
	id := uint32(cmd.Process.Pid)
	if err := cmd.Process.Release(); err != nil {
		return 0, errors.Wrapf(err, "failed to release %s", program)
	}
	return id, nil
}
