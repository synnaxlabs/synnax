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
	user, err := strconv.Atoi(os.Getenv("SUDO_UID"))
	if err != nil || os.Geteuid() != 0 {
		return nil
	}
	group, err := strconv.Atoi(os.Getenv("SUDO_GID"))
	if err != nil {
		return nil
	}
	return f.Chown(user, group)
}
