// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux || windows

package service

import (
	"os"
	"path/filepath"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	cmdinst "github.com/synnaxlabs/synnax/cmd/instrumentation"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
)

// resolvePaths makes the data, log, certificate, secrets key, and secrets folder paths
// in viper absolute against the working directory, because a service starts in another
// directory. It leaves an empty path empty.
func resolvePaths() error {
	workDir, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, key := range []string{
		cmdstart.FlagData,
		cmdinst.FlagLogFilePath,
		cert.FlagCertsDir,
		cmdstart.FlagSecretsKeyFile,
		cmdstart.FlagSecretsDir,
	} {
		if p := viper.GetString(key); p != "" && !filepath.IsAbs(p) {
			viper.Set(key, filepath.Join(workDir, p))
		}
	}
	return nil
}
