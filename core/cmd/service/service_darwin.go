// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package service

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/goback"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/x/errors"
	xos "github.com/synnaxlabs/x/os"
)

const (
	name   = "Synnax Core"
	system = "macOS"
)

// networksNote says what the setting networks does on Windows only.
const networksNote = ""

// firewallSetter returns nil. The firewall of macOS is off by default, and it lets in
// signed programs by default.
func firewallSetter() func(context.Context, bool) (undo func() error, err error) {
	return nil
}

const moveExample = `synnax service move "/Volumes/Data/Synnax Core"`

func core() macos.Host { return macos.System() }

// ConfigDir returns the directory where the service config file is stored.
func ConfigDir() string { return core().Dir() }

// ConfigPath returns the full path to the service config file.
func ConfigPath() string { return core().ConfigPath() }

func prepareConfig(_ io.Writer, path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o755)
}

// tool returns the management tool of this computer.
func tool() manager.Tool { return manager.System(core().Dir()) }

// newRunCmd returns the command that runs the Core for launchd.
func newRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "run",
		Short:  "Run the Core in this process, for launchd",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			// launchd stops the Core with SIGTERM.
			stopped, release := signal.NotifyContext(
				c.Context(),
				os.Interrupt,
				syscall.SIGTERM,
			)
			defer release()
			return session.Run(c.Context(), session.Config{
				Stop:     stopped.Done(),
				Path:     ConfigPath(),
				StateDir: core().StateDir(),
				// The Core reports that it stopped before launchd kills it.
				StopTimeout: macos.ExitTimeout - 10*time.Second,
				Starting:    func() error { return nil },
				Ready: func(ctx context.Context) error {
					return errors.Combine(core().Configure(), tool().Update(ctx))
				},
				GoBack:   findGoBack,
				Resume:   func(context.Context) error { return RequestResume() },
				Describe: describeStatus,
				Updater: updaterForClients(
					core().RequestUpdate,
					core().RequestResumeNow,
				),
			})
		},
	}
}

// customize adds the commands that launchd runs.
func customize(group, installCmd *cobra.Command, _ ...*cobra.Command) {
	installCmd.Flags().Bool(
		flagCopyData,
		false,
		"Give the service a copy of the data folder. The old folder does not change",
	)
	group.AddCommand(newRunCmd(), &cobra.Command{
		Use:    "control",
		Short:  "Answer one request of a user of this computer, for launchd",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			// launchd gives the connection of the user as the standard input.
			conn, err := net.FileConn(os.Stdin)
			if err != nil {
				return err
			}
			return errors.Combine(core().Answer(c.Context(), conn, macos.Actions{
				StartHeld: func() error { return startAndWait(c.Context(), io.Discard) },
				Stop:      hold,
				Restart:   func() error { return restart(c.Context(), io.Discard) },
				Set: func(settings []string) error {
					changes, err := setting.Parse(settings)
					if err != nil {
						return err
					}
					return changeSettings(c.Context(), io.Discard, changes)
				},
			}), conn.Close())
		},
	})
}

// findGoBack returns how an undo of the last update of data can put back its Core.
// macOS had no Core service before the management tool, so an undo never removes the
// tool.
func findGoBack(ctx context.Context, data string) (*installation.GoBack, error) {
	return goback.Find(
		ctx,
		installation.Installation{Binary: core().Binary(), Data: data},
		func(string) bool { return false },
	)
}

// trustEnvironment does nothing, because launchd sets the environment of the control
// job.
func trustEnvironment() error { return nil }

// requireAdministrator returns an error for a user other than root, who cannot change a
// job of launchd.
func requireAdministrator() error {
	if os.Geteuid() != 0 {
		return errors.New("run this command as an administrator, with sudo")
	}
	return nil
}

func install(ctx context.Context, out io.Writer) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "failed to get executable path")
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return errors.Wrap(err, "failed to resolve executable path")
	}
	if viper.GetBool(flagCopyData) {
		if err = copyData(out); err != nil {
			return err
		}
	}
	if err = resolvePaths(); err != nil {
		return errors.Wrap(err, "failed to resolve the service paths")
	}
	if err = WriteConfig(out, ConfigPath()); err != nil {
		return errors.Wrap(err, "failed to write config")
	}
	// A new file takes the group of its folder, and the config can hold secrets.
	if err = os.Chmod(ConfigPath(), 0o600); err != nil {
		return err
	}
	if err = core().Install(out, exe); err != nil {
		return err
	}
	return installTool(ctx, out, tool())
}

// copyData copies the data folder in viper into the folder of the service, and gives
// viper the copy. When the service has a config file, install keeps that file and its
// data, and copyData only says so.
func copyData(out io.Writer) error {
	exists, err := xos.FileExists(ConfigPath())
	if err != nil {
		return err
	}
	if exists {
		_, err = fmt.Fprintf(
			out,
			"Kept the settings and the data of the earlier install in %s.\n",
			ConfigDir(),
		)
		return err
	}
	data, err := core().CopyData(viper.GetString(cmdstart.FlagData))
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to use the settings in %s",
			viper.ConfigFileUsed(),
		)
	}
	viper.Set(cmdstart.FlagData, data)
	return nil
}

func uninstall(ctx context.Context, out io.Writer) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	if err := endMove(ctx); err != nil {
		return err
	}
	return core().Uninstall(ctx, out, tool())
}

// start starts the Core service. It returns at the launch, before the Core serves. For
// a user other than root, the control job of the service does it.
func start() error {
	if os.Geteuid() != 0 {
		return core().RequestStart()
	}
	return core().Start()
}

// requestRestart makes the control job restart the Core, and waits until it serves
// again.
func requestRestart(context.Context, io.Writer) error { return core().RequestRestart() }

// RequestResume makes the control job install the update that waits, unless something
// records. It needs root, and it does not wait for the update, which goes on when this
// process ends.
func RequestResume() error { return core().RequestResume() }

// startMove starts the process that does the move that waits.
func startMove() error { return core().Detach(moveArgs...) }

// resumeMove does the move that waits, in the process of startMove.
func resumeMove(ctx context.Context) error { return move.Run(ctx, moveConfig()) }

// Stop stops the Core service and waits until the Core exits. It does nothing when the
// service is not running. The Core starts again when the computer starts.
func Stop() error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	return core().Stop()
}

func installedBinary() (string, bool, error) {
	installed, err := core().Installed()
	if err != nil {
		return "", false, err
	}
	return core().Binary(), installed, nil
}

func status() (StatusInfo, error) {
	installed, err := core().Installed()
	if err != nil {
		return StatusInfo{}, err
	}
	info := StatusInfo{
		Installed:  installed,
		State:      "Stopped",
		configInfo: readConfigInfo(ConfigPath()),
	}
	// launchd has no supported way to ask for the process of a job, so the process that
	// the Core wrote down counts while it runs.
	live := false
	state, err := installation.ReadState(core().StateDir())
	if err == nil && state != nil {
		live, err = state.Live()
	}
	switch {
	case err != nil:
		info.State = "Unknown"
	case live:
		info.ProcessID = state.Process
		info.State = phaseText(state.Phase)
	}
	if info.Copies, err = installation.FindCopies(StateDir()); err != nil {
		return StatusInfo{}, err
	}
	if err = info.readState(core().StateDir()); err != nil {
		return StatusInfo{}, err
	}
	return info, nil
}

func phaseText(phase installation.Phase) string {
	switch phase {
	case installation.PhaseStarting:
		return "Starting"
	case installation.PhaseRunning:
		return "Running"
	case installation.PhaseStopping,
		installation.PhaseStopped,
		installation.PhaseFailed:
		return "Stopping"
	default:
		return string(phase)
	}
}
