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
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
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
	flagAnswer       = "answer"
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

// prepareConfig makes the folder of the config file at path, and closes it to other
// accounts. The service runs with the rights of SYSTEM and trusts that file, so
// prepareConfig returns an error when another account owns it.
func prepareConfig(out io.Writer, path string) error {
	dir := filepath.Dir(path)
	restriction, err := xfs.RestrictDir(dir)
	if err != nil {
		return err
	}
	if restriction.Foreign != "" {
		if _, err = fmt.Fprintf(
			out,
			"Warning: another account owns %s and can change the access to it. Check "+
				"all files in %s, then make the Administrators group their owner.\n",
			restriction.Foreign,
			dir,
		); err != nil {
			return err
		}
	}
	owner, err := xfs.OwnerSID(path)
	if err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	trusted, err := xfs.TrustedSIDs()
	if err != nil || slices.Contains(trusted, owner.String()) {
		return err
	}
	return setAside(path)
}

// setAside renames the config file at path, which another account owns, and returns an
// error that says what to do.
func setAside(path string) error {
	unchecked := path + ".unchecked"
	// A rename replaces a file that has the new name.
	if _, err := os.Lstat(unchecked); err == nil {
		return errors.Newf(
			"another account owns %s, so the service does not use it, and %s is in the "+
				"way of its new name. Check the two files and move them out of the "+
				"folder. Then install the service again",
			path,
			unchecked,
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(path, unchecked); err != nil {
		return err
	}
	return errors.Newf(
		"another account owned %s, so the service does not use it. It is now %s. To "+
			"keep its settings, copy it to the old name and check the copy. Then "+
			"install the service again",
		path,
		unchecked,
	)
}

// Is returns true if the current process is running as a Windows Service.
func Is() (bool, error) { return svc.IsWindowsService() }

// Run runs the Core as a Windows service.
func Run() error {
	return svc.Run(name, scm.Handler{
		Ready: func(ctx context.Context) error {
			tool, err := tool()
			if err == nil {
				err = tool.Update(ctx)
			}
			return errors.Combine(core().Configure(), err)
		},
		ConfigPath: ConfigPath(),
		StateDir:   installation.StateDir(),
	})
}

// tool returns the management tool beside the binary of the service.
func tool() (manager.Tool, error) {
	binary, err := core().Binary()
	if err != nil {
		return manager.Tool{}, err
	}
	return manager.System(filepath.Dir(binary)), nil
}

// customize adds the flags that only Windows has. The management tool can start each
// command of changes through UAC and get its result.
func customize(_, installCmd *cobra.Command, changes ...*cobra.Command) {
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
	for _, change := range changes {
		answerTool(change)
	}
}

// answerTool gives c a hidden flag that also sends its result to the pipe with an ID.
func answerTool(c *cobra.Command) {
	id := c.Flags().String(flagAnswer, "", "ID of the pipe that gets the result")
	lo.Must0(c.Flags().MarkHidden(flagAnswer))
	change := c.RunE
	c.RunE = func(c *cobra.Command, args []string) error {
		if *id == "" {
			return change(c, args)
		}
		c.SilenceUsage = true
		err := trustProgramData()
		if err == nil {
			err = change(c, args)
		}
		return errors.Combine(err, answer.Send(*id, err))
	}
}

// trustProgramData sets the ProgramData variable to the folder that Windows has. A user
// can set the variable for each process that Windows starts for them, also for one with
// the rights of an administrator, and that process must not follow it.
func trustProgramData() error {
	dir, err := windows.KnownFolderPath(
		windows.FOLDERID_ProgramData,
		windows.KF_FLAG_DEFAULT,
	)
	if err != nil {
		return err
	}
	return os.Setenv("ProgramData", dir)
}

func install(ctx context.Context, out io.Writer) error {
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
	if err = WriteConfig(out, ConfigPath()); err != nil {
		return errors.Wrap(err, "failed to write config")
	}
	startType := installation.StartTypeManual
	if viper.GetBool(flagDelayedStart) {
		startType = installation.StartTypeDelayed
	} else if viper.GetBool(flagAutoStart) {
		startType = installation.StartTypeAutomatic
	}
	if err = core().Install(exePath, startType); err != nil {
		return err
	}
	return installTool(ctx, out, manager.System(filepath.Dir(exePath)))
}

// requireAdministrator returns an error for a process without the rights of an
// administrator, which cannot change the service.
func requireAdministrator() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this command as an administrator")
	}
	return nil
}

func uninstall(ctx context.Context) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	// Windows forgets the path of the binary with the service.
	tool, err := tool()
	if err != nil {
		return err
	}
	if err = core().Uninstall(); err != nil {
		return err
	}
	return errors.Combine(
		installation.RemoveHold(installation.StateDir()),
		tool.Remove(ctx),
	)
}

// FinishUndo makes this computer fit Core version v, which an undo of an update put
// back. A Core from before the management tool does not keep the tool and the state
// folder up to date, so for such a version FinishUndo removes them, and says so on w
// first. It does nothing without a Core service.
func FinishUndo(ctx context.Context, w io.Writer, v string) error {
	if manager.InVersion(v) {
		return nil
	}
	tool, err := tool()
	if err != nil {
		return errors.Skip(err, scm.ErrNotInstalled)
	}
	if _, err = fmt.Fprintf(
		w,
		"Core %s has no management tool, so this undo removes the tool.\n",
		v,
	); err != nil {
		return err
	}
	return errors.Combine(tool.Remove(ctx), os.RemoveAll(installation.StateDir()))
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
