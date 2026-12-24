// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package service

import (
	"os"
	"strconv"

	"github.com/spf13/cobra"
)

// answerData does nothing outside Windows, where no program starts the command for the
// management tool.
func answerData(*cobra.Command, func() ([]byte, error)) {}

// giveToCaller makes the user behind sudo the owner of f, so they can share it.
func giveToCaller(f *os.File) error {
	uid, gid := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID")
	if os.Geteuid() != 0 || uid == "" || gid == "" {
		return nil
	}
	user, err := strconv.Atoi(uid)
	if err != nil {
		return err
	}
	group, err := strconv.Atoi(gid)
	if err != nil {
		return err
	}
	return f.Chown(user, group)
}
