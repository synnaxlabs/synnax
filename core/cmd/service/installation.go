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
	"path/filepath"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
)

// ErrPortInUse marks the error of Launch when the new process of the Core stopped
// because another program holds a port of the Core. The operating system starts such a
// Core again until the port is free.
var ErrPortInUse = launch.ErrPortInUse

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
