// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

func stateDir() string { return installation.StateDir() }

// readLog returns the end of the log in the file at path, up to limit bytes.
func readLog(path string, limit int) ([]byte, error) {
	return installation.ReadLog(path, limit)
}

// answerData gives c a hidden flag that sends what read returns to the pipe with an ID,
// and nowhere else. The management tool then saves the bytes with the rights of its
// user, so a command with the rights of an administrator opens no path of that user.
func answerData(c *cobra.Command, read func() ([]byte, error)) {
	id := answerFlag(c)
	printData := c.RunE
	c.RunE = func(c *cobra.Command, args []string) error {
		if *id == "" {
			return printData(c, args)
		}
		c.SilenceUsage = true
		var data []byte
		err := trustProgramData()
		if len(args) > 0 {
			err = errors.Mark(
				errors.New("a command that answers a pipe takes no path"),
				validate.ErrValidation,
			)
		}
		if err == nil {
			data, err = read()
		}
		return errors.Combine(err, answer.Send(*id, data, err))
	}
}

// giveToCaller does nothing, because an administrator can read each file.
func giveToCaller(*os.File) error { return nil }
