// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"path/filepath"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
)

// Service is the service of the operating system that this process is.
type Service struct {
	// Describe returns the state of the service as text.
	Describe func() (string, error)
	// CheckRestart returns an error when the operating system does not start the Core
	// again after it exits with an error.
	CheckRestart func() error
}

// ErrRestart ends a Core that an administrator restarts from a client. The service
// manager starts the Core again after an error.
var ErrRestart = errors.New("an administrator restarts the Core")

// Restarts holds a request to restart the Core until the Core can stop. Its capacity is
// one.
type Restarts chan struct{}

// NewRestarts returns a Restarts with no request.
func NewRestarts() Restarts { return make(Restarts, 1) }

// Request asks for a restart. It returns at once, and a second request does nothing.
func (r Restarts) Request() {
	select {
	case r <- struct{}{}:
	default:
	}
}

// DataDir returns the absolute path of the data folder in the config, or an empty path
// when the config names none or keeps the data in memory.
func DataDir() (string, error) {
	data := viper.GetString(FlagData)
	if data == "" || viper.GetBool(FlagMem) {
		return "", nil
	}
	return filepath.Abs(data)
}

// hosted returns the part of the config of a Core that is the service s. log gets its
// log when the config names no log file. The state stays in memory, because no program
// reads it from a file here.
func (s Service) hosted(
	ins alamos.Instrumentation,
	log *installation.LogBuffer,
	restarts Restarts,
) (CoreConfig, error) {
	data, err := DataDir()
	if err != nil {
		return CoreConfig{}, err
	}
	reporter, err := installation.OpenReporter(installation.ReporterConfig{
		Instrumentation: ins.Child("installation"),
		Version:         version.Get(),
		Data:            data,
	})
	if err != nil {
		return CoreConfig{}, err
	}
	service, err := installation.NewService(installation.ServiceConfig{
		Reporter:   reporter,
		ConfigPath: viper.ConfigFileUsed(),
		LogPath:    viper.GetString(instrumentation.FlagLogFilePath),
		LogBuffer:  log,
		Describe:   s.Describe,
		Restart: func() error {
			if err := s.CheckRestart(); err != nil {
				return err
			}
			restarts.Request()
			return nil
		},
	})
	if err != nil {
		reporter.Close(nil)
		return CoreConfig{}, err
	}
	return CoreConfig{Reporter: reporter, Installation: service}, nil
}
