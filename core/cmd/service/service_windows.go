// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package service

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	name             = "SynnaxCore"
	system           = "Windows"
	flagAutoStart    = "auto-start"
	flagDelayedStart = "delayed-start"
)

func core() scm.Service { return scm.Service{Name: name} }

// ConfigDir returns the directory where the service config file is stored.
func ConfigDir() string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = "C:\\ProgramData"
	}
	return filepath.Join(programData, "Synnax")
}

// ConfigPath returns the full path to the service config file.
func ConfigPath() string { return filepath.Join(ConfigDir(), "config.yaml") }

func makeConfigDir(dir string) error {
	_, err := xfs.RestrictDir(dir)
	return err
}

// Is returns true if the current process is running as a Windows Service.
func Is() (bool, error) { return svc.IsWindowsService() }

// Run runs the Core as a Windows service.
func Run() error {
	return svc.Run(name, scm.Handler{
		Service:    core(),
		ConfigPath: ConfigPath(),
		StateDir:   installation.StateDir(),
	})
}

// customize adds the flags that only Windows has.
func customize(_, installCmd *cobra.Command) {
	installCmd.Flags().Bool(
		flagAutoStart,
		true,
		"Start the service automatically when Windows starts",
	)
	installCmd.Flags().Bool(
		flagDelayedStart,
		false,
		"Delay service start until after Windows startup completes",
	)
}

func install() error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	exePath, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "failed to get executable path")
	}
	if exePath, err = filepath.Abs(exePath); err != nil {
		return errors.Wrap(err, "failed to get absolute executable path")
	}
	if err = resolvePaths(); err != nil {
		return errors.Wrap(err, "failed to resolve the service paths")
	}
	if err = WriteConfig(ConfigPath()); err != nil {
		return errors.Wrap(err, "failed to write config")
	}
	startType := installation.StartTypeManual
	if viper.GetBool(flagDelayedStart) {
		startType = installation.StartTypeDelayed
	} else if viper.GetBool(flagAutoStart) {
		startType = installation.StartTypeAutomatic
	}
	return core().Install(exePath, startType)
}

// requireAdministrator returns an error for a process without the rights of an
// administrator, which cannot change the service.
func requireAdministrator() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this command as an administrator")
	}
	return nil
}

func uninstall() error {
	if err := core().Uninstall(); err != nil {
		return err
	}
	return installation.RemoveHold(installation.StateDir())
}

// Start starts the Core service. It returns at the launch, before the Core serves.
func Start() error { return core().Start() }

// Stop stops the Core service and waits until the Core exits. It does nothing when the
// service is not running.
func Stop() error { return core().Stop() }

func installedBinary() (string, bool, error) {
	binary, err := core().Binary()
	if errors.Is(err, scm.ErrNotInstalled) {
		return "", false, nil
	}
	return binary, err == nil, err
}

func status() (StatusInfo, error) {
	info := StatusInfo{ConfigPath: ConfigPath()}
	if st, err := core().Status(); err == nil {
		info.Installed = true
		info.State = st.State
		info.ProcessID = st.Process
		info.Exit = st.Exit
	} else if !errors.Is(err, scm.ErrNotInstalled) {
		return info, err
	}
	return info, info.readFiles(installation.StateDir())
}
