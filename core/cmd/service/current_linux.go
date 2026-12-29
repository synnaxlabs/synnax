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
	"strconv"

	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Current returns the Core service when systemd runs this process as its main process,
// and nil when it does not.
func Current() (*cmdstart.Service, error) {
	// systemd sets the variable for each process of a unit.
	if os.Getenv("INVOCATION_ID") == "" {
		return nil, nil
	}
	props, err := show("MainPID")
	if err != nil {
		return nil, err
	}
	if props["MainPID"] != strconv.Itoa(os.Getpid()) {
		return nil, nil
	}
	return &cmdstart.Service{Describe: describeStatus, CheckRestart: checkRestart}, nil
}

// checkRestart returns an error when systemd does not start the Core again after it
// exits with an error. A person can write their own unit, or change the one that
// install wrote.
func checkRestart() error {
	props, err := show("Restart")
	if err != nil {
		return err
	}
	switch policy := props["Restart"]; policy {
	case "always", "on-failure":
		return nil
	default:
		return errors.Wrapf(
			validate.ErrValidation,
			"systemd does not start the Core again, because the unit %s has Restart=%s",
			name,
			policy,
		)
	}
}
