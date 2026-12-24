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
	"github.com/synnaxlabs/synnax/cmd/service/internal/idle"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config describes the Core that Run runs.
type Config struct {
	// Path is the path of the config file.
	//
	// [REQUIRED]
	Path string
	// StateDir is the state folder, where Run reports the state of the Core.
	//
	// [REQUIRED]
	StateDir string
	// StopTimeout is how long the Core can take to stop.
	//
	// [REQUIRED]
	StopTimeout time.Duration
	// Starting is called before the Core starts. Its error is a warning in the log.
	//
	// [REQUIRED]
	Starting func() error
	// Ready is called once the Core serves, with a context that a stop cancels. Its
	// error is a warning in the log.
	//
	// [REQUIRED]
	Ready func(context.Context) error
	// GoBack returns how this computer can undo the last update of the data in a
	// folder, or nil when it cannot. Its error is a warning in the log.
	//
	// [REQUIRED]
	GoBack func(ctx context.Context, data string) (*installation.GoBack, error)
	// Resume starts the update that waits, as idle.Config.Resume does.
	//
	// [REQUIRED]
	Resume func(context.Context) error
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
	if err = cfg.Starting(); err != nil {
		ins.L.Warn("failed to prepare the service", zap.Error(err))
	}
	reportGoBack := func() {
		if data == "" {
			return
		}
		back, err := cfg.GoBack(ctx, data)
		if err != nil {
			ins.L.Warn("failed to find how to undo the last update", zap.Error(err))
		}
		reporter.GoBack(back)
	}
	if err = configErr; err == nil {
		err = run(ctx, cfg, ins, reporter, reportGoBack)
	}
	if err = errors.Skip(err, context.Canceled); err != nil {
		ins.L.Error("service failed", zap.Error(err))
	}
	if ctx.Err() != nil {
		err = nil
	}
	// The start of a new version can fail before the Core serves.
	if err != nil {
		reportGoBack()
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
	if err = viper.ReadInConfig(); err != nil {
		return ins, closeLog, "", errors.Mark(
			errors.Wrap(err, "failed to read service configuration"),
			validate.ErrValidation,
		)
	}
	if data, err = dataDir(); err != nil {
		return ins, closeLog, "", err
	}
	configured, closeFile, err := instrumentation.Configure()
	if err != nil {
		return ins, closeLog, data, err
	}
	return configured, closeFile, data, nil
}

// dataDir returns the absolute path of the data folder in the config, or an empty path
// when the config names none or keeps the data in memory.
func dataDir() (string, error) {
	data := viper.GetString(start.FlagData)
	if data == "" || viper.GetBool(start.FlagMem) {
		return "", nil
	}
	return filepath.Abs(data)
}

func run(
	ctx context.Context,
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
	reportGoBack func(),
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
		reportGoBack()
		defer resumeWhenIdle(ctx, cfg, ins, reporter)()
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

// resumeWhenIdle calls idle.Watch in the background. The caller must call the result to
// end it.
func resumeWhenIdle(
	ctx context.Context,
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		idle.Watch(ctx, idle.Config{
			Instrumentation: ins,
			StateDir:        cfg.StateDir,
			Idle:            reporter.Idle,
			Resume:          cfg.Resume,
			Clock:           xtime.Real,
		})
	}()
	return func() { cancel(); <-done }
}
