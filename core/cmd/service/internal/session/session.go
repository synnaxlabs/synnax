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

// Config describes the Core that Run runs. Each field is required.
type Config struct {
	// Path is the path of the config file.
	Path string
	// StateDir is the state folder, where Run reports the state of the Core.
	StateDir string
	// StopTimeout is how long the Core can take to stop.
	StopTimeout time.Duration
	// Ready is called once the Core serves. Its error is a warning in the log.
	Ready func() error
}

// Run runs the Core until it fails, or until ctx ends, which is the request of the
// service manager to stop it. It returns what the service manager must see: it starts
// the Core again after an error, and leaves it stopped after nil. So Run returns nil
// after each stop that the service manager asked for, and for an error that a new start
// cannot fix.
func Run(ctx context.Context, cfg Config) error {
	ins, configErr := readConfig(cfg.Path)
	reporter, err := installation.OpenReporter(installation.ReporterConfig{
		Instrumentation: ins.Child("installation"),
		Dir:             cfg.StateDir,
		Version:         version.Get(),
	})
	if err != nil {
		ins.L.Warn("the Core reports no state", zap.Error(err))
	}
	if err = configErr; err == nil {
		err = run(ctx, cfg, ins, reporter)
	}
	if err = errors.Skip(err, context.Canceled); err != nil {
		ins.L.Error("service failed", zap.Error(err))
	}
	if ctx.Err() != nil {
		err = nil
	}
	reporter.Close(exit.Cause(err))
	if code := exit.Code(err); code == exit.DataRefused || code == exit.Config {
		return nil
	}
	return err
}

func readConfig(path string) (alamos.Instrumentation, error) {
	viper.SetConfigFile(path)
	if err := viper.ReadInConfig(); err != nil {
		return alamos.Instrumentation{}, errors.Mark(
			errors.Wrap(err, "failed to read service configuration"),
			validate.ErrValidation,
		)
	}
	return instrumentation.Configure()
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
	core, err := start.New(coreCfg, start.CoreConfig{Reporter: reporter})
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	// The Core gets no ctx, because a canceled context does not let it stop cleanly.
	go func() { result <- core.Run(context.Background()) }()
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
	case <-core.Ready():
		if err = cfg.Ready(); err != nil {
			ins.L.Warn("failed to set up the service", zap.Error(err))
		}
	}
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
	}
	core.Stop()
	select {
	case err = <-result:
		return err
	case <-time.After(cfg.StopTimeout):
		return errors.Newf("the Core did not stop within %s", cfg.StopTimeout)
	}
}
