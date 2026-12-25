// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service

import (
	"context"
	"io"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

// startAndWait ends a hold, starts the service, and waits until the Core serves. It
// writes each step of the start to w. It does nothing when the Core serves already.
func startAndWait(ctx context.Context, w io.Writer) error {
	return launch.Launch(ctx, w, launch.Config{
		Dir:   installation.StateDir(),
		Gate:  core(),
		Start: Start,
		Look:  core().Look(),
	})
}

// hold stops the Core service and blocks each start until startAndWait ends the hold.
func hold() error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	if err := launch.Hold(installation.StateDir(), core()); err != nil {
		return err
	}
	return Stop()
}

// CheckHold returns an error while an administrator holds the Core, which must not
// start then.
func CheckHold() error { return launch.CheckHold(installation.StateDir(), core()) }

// Lookup returns the Core service on this host, or false when none is installed.
func Lookup() (Installation, bool, error) {
	binary, installed, err := installedBinary()
	if err != nil || !installed {
		return Installation{}, false, err
	}
	v := viper.New()
	v.SetConfigFile(ConfigPath())
	if err = v.ReadInConfig(); err != nil {
		return Installation{}, false, errors.Wrap(
			err,
			"failed to read service configuration (are you running as administrator?)",
		)
	}
	return Installation{Binary: binary, Data: v.GetString(cmdstart.FlagData)}, true, nil
}
