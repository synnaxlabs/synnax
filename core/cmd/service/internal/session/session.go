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
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/service/internal/idle"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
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
	// Stop closes when the service manager asks for a stop.
	//
	// [OPTIONAL] - Defaults to nil. The Core then runs until it fails or restarts.
	Stop <-chan struct{}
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
	// Describe returns the state of the service in the operating system, as text.
	//
	// [OPTIONAL]
	Describe func() (string, error)
	// Restart makes the operating system restart the service. It returns before the
	// Core stops. When it is nil, Run ends with an error for a restart, because the
	// service manager then starts the Core again.
	//
	// [OPTIONAL]
	Restart func() error
	// Restarts gets a value when a user of this computer asks for a restart. Run then
	// calls Restart, and its error is a warning in the log.
	//
	// [OPTIONAL] - Defaults to nil. Restart is required with it.
	Restarts <-chan struct{}
	// Updater updates the Core for its clients, as installation.ServiceConfig.Updater
	// does.
	//
	// [OPTIONAL] - Defaults to nil. Clients then cannot update the Core.
	Updater *installation.Updater
}

// Run runs the Core until it fails, or until the service manager asks for a stop with
// cfg.Stop. The Core stays live on ctx while it stops, so do not end ctx to stop it.
// Run returns what the service manager must see: it starts the Core again after an
// error, and leaves it stopped after nil. So Run returns nil after each stop that the
// service manager asked for, and for an error that a new start cannot fix.
func Run(ctx context.Context, cfg Config) error {
	var copies installation.Copies
	ins, closeLog, data, configErr := readConfig(cfg.Path, &copies)
	defer func() {
		// An error here would start the Core again after a stop.
		if err := errors.Combine(closeLog(), copies.Close()); err != nil {
			ins.L.Warn("failed to close the log", zap.Error(err))
		}
	}()
	// The state folder and the logs are in this folder, so it closes before they open.
	start.RestrictConfigDir(ins, cfg.Path)
	reporter, err := installation.OpenReporter(
		reporterConfig(cfg, ins, data, configErr),
	)
	if err != nil {
		ins.L.Warn("the Core reports no state", zap.Error(err))
	}
	openCopies(&copies, cfg, ins)
	if err = cfg.Starting(); err != nil {
		ins.L.Warn("failed to prepare the service", zap.Error(err))
	}
	reportGoBack := func(ctx context.Context) {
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
		err = checkData(ins, cfg.StateDir, data)
	}
	if err == nil {
		err = xfs.ExplainDenied(run(ctx, cfg, ins, reporter, reportGoBack))
	}
	err = errors.Skip(err, context.Canceled)
	restart := errors.Is(err, start.ErrRestart)
	if restart {
		ins.L.Info(err.Error())
	} else if err != nil {
		ins.L.Error("service failed", zap.Error(err))
	}
	select {
	case <-cfg.Stop:
		err = nil
	default:
	}
	if restart {
		reporter.Close(nil)
		return err
	}
	// The start of a new version can fail before the Core serves.
	if err != nil {
		reportGoBack(ctx)
	}
	reporter.Close(exit.Cause(err))
	if code := exit.Code(err); code == exit.DataRefused || code == exit.Config {
		return nil
	}
	return err
}

// openCopies opens the copies of the config file and the logs that every user can read.
// The Core also runs without them, so an error is a warning in the log.
func openCopies(copies *installation.Copies, cfg Config, ins alamos.Instrumentation) {
	if err := copies.Open(installation.CopiesConfig{
		Dir:          cfg.StateDir,
		ConfigPath:   cfg.Path,
		CrashLogPath: crashLogPath(),
	}); err != nil {
		ins.L.Warn(
			"failed to write the copies that every user can read",
			zap.Error(err),
		)
	}
}

// reporterConfig returns the config of the Reporter of a Core that holds its data in
// data. It has no settings when the config file cannot give them, and logs a warning
// unless configErr, the error of readConfig, already tells why.
func reporterConfig(
	cfg Config,
	ins alamos.Instrumentation,
	data string,
	configErr error,
) installation.ReporterConfig {
	reporterCfg := installation.ReporterConfig{
		Instrumentation: ins.Child("installation"),
		Dir:             cfg.StateDir,
		Version:         version.Get(),
		Data:            data,
		ConsoleUpdates:  new(installation.ConsoleUpdates(cfg.Path)),
	}
	if settings, err := setting.Read(cfg.Path); err == nil {
		reporterCfg.Settings = &settings
	} else if configErr == nil {
		ins.L.Warn("the Core reports no settings", zap.Error(err))
	}
	return reporterCfg
}

// readConfig reads the config file at path, and gives each entry of the log to copies.
// It returns the data folder that the file names also when another value in the file is
// wrong. The caller always calls closeLog.
func readConfig(path string, copies io.Writer) (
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
	configured, closeFile, err := instrumentation.Configure(copies)
	if err != nil {
		return ins, closeLog, data, err
	}
	return configured, closeFile, data, nil
}

// checkData returns an error when the start would make an empty data folder in place of
// one on a disk that is not connected. The service manager starts the Core again, so
// it runs once the disk is there.
func checkData(ins alamos.Instrumentation, stateDir, data string) error {
	if data == "" {
		return nil
	}
	last, err := installation.ReadMove(stateDir)
	if err != nil {
		ins.L.Warn("failed to read the last move of the data", zap.Error(err))
	}
	return installation.CheckData(data, last)
}

// crashLogPath returns the path of the crash log, which stands beside the log. It is
// empty when the config file names no log.
func crashLogPath() string {
	path := viper.GetString(instrumentation.FlagLogFilePath)
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(path), installation.CrashLogFile)
}

func run(
	ctx context.Context,
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
	reportGoBack func(context.Context),
) error {
	if path := crashLogPath(); path != "" {
		if err := installation.OpenCrashLog(path); err != nil {
			ins.L.Warn("failed to open the crash log", zap.Error(err))
		}
	}
	restarts := start.NewRestarts()
	core, err := newCore(cfg, ins, reporter, restarts)
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	// The Core needs a live context to stop cleanly, so it does not run on live.
	go func() { result <- core.Run(ctx) }()
	live, end := untilStop(ctx, cfg.Stop)
	defer end()
	select {
	case err = <-result:
		return err
	case <-live.Done():
	case <-core.Ready():
		if err = cfg.Ready(live); err != nil {
			ins.L.Warn("failed to set up the service", zap.Error(err))
		}
		reportGoBack(live)
		defer watch(live, cfg, ins, reporter)()
	}
	var stopped error
	select {
	case err = <-result:
		return err
	case <-live.Done():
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

// untilStop returns a child of ctx that also ends once stop closes, and the function
// that releases it.
func untilStop(
	ctx context.Context,
	stop <-chan struct{},
) (context.Context, context.CancelFunc) {
	ctx, end := context.WithCancel(ctx)
	go func() {
		select {
		case <-stop:
			end()
		case <-ctx.Done():
		}
	}()
	return ctx, end
}

// newCore returns the Core that the config at cfg.Path describes, with the service that
// its clients see. A client that restarts the Core calls cfg.Restart, or restarts when
// cfg has none.
func newCore(
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
	restarts start.Restarts,
) (*start.Core, error) {
	coreCfg, err := start.GetCoreConfigFromViper(ins, cfg.Path)
	if err != nil {
		return nil, err
	}
	service, err := installation.NewService(installation.ServiceConfig{
		Instrumentation: ins.Child("installation"),
		Reporter:        reporter,
		ConfigPath:      cfg.Path,
		LogPath:         viper.GetString(instrumentation.FlagLogFilePath),
		Describe:        cfg.Describe,
		Updater:         cfg.Updater,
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
	return start.New(coreCfg, start.CoreConfig{
		Reporter:     reporter,
		Installation: service,
	})
}

// watch starts an update that waits, reports the setting for updates from the Console,
// and restarts the Core for a user of this computer, in the background. The caller must
// call the result to end it.
func watch(
	ctx context.Context,
	cfg Config,
	ins alamos.Instrumentation,
	reporter *installation.Reporter,
) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		idle.Watch(ctx, idle.Config{
			Instrumentation: ins,
			StateDir:        cfg.StateDir,
			Idle:            reporter.Idle,
			Resume:          cfg.Resume,
			Clock:           xtime.Real,
		})
	})
	wg.Go(func() { watchConsoleUpdates(ctx, cfg.Path, reporter) })
	wg.Go(func() { watchRestarts(ctx, cfg, ins) })
	return func() { cancel(); wg.Wait() }
}

// watchRestarts calls cfg.Restart for each value of cfg.Restarts, until ctx is done.
func watchRestarts(ctx context.Context, cfg Config, ins alamos.Instrumentation) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-cfg.Restarts:
			ins.L.Info("a user of this computer asks for a restart")
			if err := cfg.Restart(); err != nil {
				ins.L.Warn("the Core does not restart", zap.Error(err))
			}
		}
	}
}

// settingInterval is the time between two looks at the config file.
const settingInterval = time.Second

// watchConsoleUpdates reports the setting for updates from the Console each time the
// config file at path changes, until ctx is done. The setting itself needs no watch,
// because the Core reads it for each request.
func watchConsoleUpdates(
	ctx context.Context,
	path string,
	reporter *installation.Reporter,
) {
	ticker := time.NewTicker(settingInterval)
	defer ticker.Stop()
	var last os.FileInfo
	for {
		// Windows cannot replace a file that is open, so an unchanged file stays
		// closed.
		info, err := os.Stat(path)
		if err != nil {
			reporter.ConsoleUpdates(false)
			last = nil
		} else if last == nil || !os.SameFile(info, last) ||
			!info.ModTime().Equal(last.ModTime()) || info.Size() != last.Size() {
			reporter.ConsoleUpdates(installation.ConsoleUpdates(path))
			last = info
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
