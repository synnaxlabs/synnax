// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package service provides the commands that run the Core as a service of the operating
// system, and the controls that `synnax update` and `synnax purge` use on it.
package service

import (
	"os"
	"path/filepath"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

// ErrPortInUse marks the error of Launch when the new process of the Core stopped
// because another program holds a port of the Core. The operating system starts such a
// Core again until the port is free.
var ErrPortInUse = launch.ErrPortInUse

// Installation is the Core service on this host.
type Installation struct {
	// Binary is the path of the Core binary that the service runs.
	Binary string
	// Data is the data directory of the Core that the service runs.
	Data string
}

// Old returns the path of the binary that the last update replaced.
func (i Installation) Old() string { return i.Binary + ".old" }

// New returns the path of the binary that an update checks before it installs it.
func (i Installation) New() string { return i.Binary + ".new" }

// Waiting returns the path of the binary of an update that waits.
func (i Installation) Waiting() string { return i.Binary + ".waiting" }

// ForgetUpdate removes the last update from the state folder dir, and the binary of an
// update that waits.
func (i Installation) ForgetUpdate(dir string) error {
	if err := installation.RemoveUpdate(dir); err != nil {
		return err
	}
	return errors.Skip(os.Remove(i.Waiting()), os.ErrNotExist)
}

// DataDir returns the absolute data directory that the data flag names, or the data
// directory of the Core service when the flag is not set and the service is installed.
func DataDir() (string, error) {
	if !viper.IsSet(cmdstart.FlagData) {
		inst, installed, err := Lookup()
		if err != nil {
			return "", err
		}
		if installed {
			return filepath.Clean(inst.Data), nil
		}
	}
	return filepath.Abs(viper.GetString(cmdstart.FlagData))
}
