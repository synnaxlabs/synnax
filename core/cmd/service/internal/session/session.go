// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package session runs the Core of the service in this process.
package session

import (
	"context"
	"path/filepath"
	"time"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config describes the Core that Run runs. Each field but Describe and
// Restart is required.
type Config struct {
	// Path is the path of the config file.
	Path string
	// StateDir is the state folder, where Run reports the state of the Core.
	StateDir string
	// StopTimeout is how long the Core can take to stop.
	StopTimeout time.Duration
	// Ready is called once the Core serves, with a context that a stop cancels. Its
	// error is a warning in the log.
	Ready func(context.Context) error
	// Describe returns the state of the service in the operating system, as text.
	Describe func() (string, error)
	// Restart makes the operating system restart the service. It returns before the
	// Core stops. When it is nil, Run ends with an error for a restart, because the
	// service manager then starts the Core again.
	Restart func() error
}

// Run runs the Core until it fails, or until ctx ends, which is the request of the
// service manager to stop it. It returns what the service manager must see: it starts
// the Core again after an error, and leaves it stopped after nil. So Run returns nil
// after each stop that the service manager asked for, and for an error that a new start
// cannot fix.
func Run(ctx context.Context, cfg Config) error {
	ins, closeLog, data, configErr := readConfig(cfg.Path)
	defer func() {
		// An error here would start the Core again after a stop.
		if err := closeLog(); err != nil {
			ins.L.Warn("failed to close the log", zap.Error(err))
		}
	}()
	// The state folder and the logs are in this folder, so it closes before they open.
	start.RestrictConfigDir(ins, cfg.Path)
	reporter, err := installation.OpenReporter(installation.ReporterConfig{
		Instrumentation: ins.Child("installation"),
		Dir:             cfg.StateDir,
		Version:         version.Get(),
		Data:            data,
	})
	if err != nil {
		ins.L.Warn("the Core reports no state", zap.Error(err))
	}
	if err = configErr; err == nil {
		err = run(ctx, cfg, ins, reporter)
	}
	err = errors.Skip(err, context.Canceled)
	restart := errors.Is(err, start.ErrRestart)
	if restart {
		ins.L.Info(err.Error())
	} else if err != nil {
		ins.L.Error("service failed", zap.Error(err))
	}
	if ctx.Err() != nil {
		err = nil
	}
	if restart {
		reporter.Close(nil)
		return err
	}
	reporter.Close(exit.Cause(err))
	if code := exit.Code(err); code == exit.DataRefused || code == exit.Config {
		return nil
	}
	return err
}

// readConfig reads the config file at path. It returns the data folder that the file
// names also when another value in the file is wrong. The caller always calls closeLog.
func readConfig(path string) (
	ins alamos.Instrumentation,
	closeLog func() error,
	data string,
	err error,
) {
	closeLog = func() error { return nil }
	viper.SetConfigFile(path)
	if err = start.ReadConfigFile(viper.GetViper()); err != nil {
		return ins, closeLog, "", errors.Mark(
			errors.Wrap(err, "failed to read service configuration"),
			validate.ErrValidation,
		)
	}
	if data, err = start.DataDir(); err != nil {
		return ins, closeLog, "", err
	}
	configured, closeFile, err := instrumentation.Configure()
	if err != nil {
		return ins, closeLog, data, err
	}
	return configured, closeFile, data, nil
}

func run(
	ctx context.Context,
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
) error {
	if path := viper.GetString(instrumentation.FlagLogFilePath); path != "" {
		path = filepath.Join(filepath.Dir(path), installation.CrashLogFile)
		if err := installation.OpenCrashLog(path); err != nil {
			ins.L.Warn("failed to open the crash log", zap.Error(err))
		}
	}
	coreCfg, err := start.GetCoreConfigFromViper(ins, cfg.Path)
	if err != nil {
		return err
	}
	restarts := start.NewRestarts()
	service, err := installation.NewService(installation.ServiceConfig{
		Reporter:   reporter,
		ConfigPath: cfg.Path,
		LogPath:    viper.GetString(instrumentation.FlagLogFilePath),
		Describe:   cfg.Describe,
		Restart: func() error {
			if cfg.Restart != nil {
				return cfg.Restart()
			}
			restarts.Request()
			return nil
		},
	})
	if err != nil {
		ins.L.Warn("clients cannot see the service of the Core", zap.Error(err))
	}
	core, err := start.New(coreCfg, start.CoreConfig{
		Reporter:     reporter,
		Installation: service,
	})
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	// A canceled context does not let the Core stop cleanly.
	go func() { result <- core.Run(context.WithoutCancel(ctx)) }()
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
	case <-core.Ready():
		if err = cfg.Ready(ctx); err != nil {
			ins.L.Warn("failed to set up the service", zap.Error(err))
		}
	}
	var stopped error
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
	case <-restarts:
		stopped = start.ErrRestart
	}
	core.Stop()
	select {
	case err = <-result:
		if err = errors.Skip(err, context.Canceled); err != nil {
			return err
		}
		return stopped
	case <-time.After(cfg.StopTimeout):
		return errors.Newf("the Core did not stop within %s", cfg.StopTimeout)
	}
}
