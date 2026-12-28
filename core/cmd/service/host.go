// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

const flagAnswer = "answer"

// AnswerTool makes execute the work of c, and lets the management tool ask for c. The
// tool then gets the error of execute as the answer, and execute gets the content that
// the tool sends, such as a file or a password. For a person, tool is nil.
func AnswerTool(
	c *cobra.Command,
	execute func(c *cobra.Command, args []string, tool io.Reader) error,
) {
	id := answerFlag(c)
	c.RunE = func(c *cobra.Command, args []string) error {
		if *id == "" {
			return execute(c, args, nil)
		}
		return answerRequest(c, *id, func(tool io.Reader) ([]byte, error) {
			return nil, execute(c, args, tool)
		})
	}
}

// answerData gives c a hidden flag that sends what read returns to the management tool,
// and nowhere else. The tool saves the bytes itself, as its own user.
func answerData(c *cobra.Command, read func() ([]byte, error)) {
	id := answerFlag(c)
	printData := c.RunE
	c.RunE = func(c *cobra.Command, args []string) error {
		if *id == "" {
			return printData(c, args)
		}
		return answerRequest(c, *id, func(io.Reader) ([]byte, error) {
			if len(args) > 0 {
				return nil, errors.Mark(
					errors.New("a command that answers the tool takes no path"),
					validate.ErrValidation,
				)
			}
			return read()
		})
	}
}

// answerFlag gives c the hidden flag with the ID of the connection to the management
// tool.
func answerFlag(c *cobra.Command) *string {
	id := c.Flags().String(flagAnswer, "", "ID of the connection for the result")
	lo.Must0(c.Flags().MarkHidden(flagAnswer))
	return id
}

// answerRequest does the work of c for the management tool, which gets the data and the
// error of do over the connection with the given ID.
func answerRequest(
	c *cobra.Command,
	id string,
	do func(tool io.Reader) ([]byte, error),
) error {
	c.SilenceUsage = true
	conn, err := answer.Open(id, c.InOrStdin())
	if err != nil {
		return err
	}
	var data []byte
	if err = trustEnvironment(); err == nil {
		data, err = do(answer.NewFile(conn))
	}
	return errors.Combine(err, conn.Answer(data, err))
}

// startAndWait ends a hold, starts the service, and waits until the Core serves. It
// writes each step of the start to w. It does nothing when the Core serves already.
func startAndWait(ctx context.Context, w io.Writer) error {
	return launch.Launch(ctx, w, launchConfig())
}

// restart stops the service, starts it, and waits until the Core serves. It changes
// nothing while a hold is on, and leaves none. A user who may not stop the service asks
// for the restart instead.
func restart(ctx context.Context, w io.Writer) error {
	if requireAdministrator() != nil {
		return requestRestart(ctx, w)
	}
	return launch.Restart(ctx, w, Stop, launchConfig())
}

// changeSetting changes the setting key to value in the config file, and restarts the
// Core with it when the setting needs that. When the Core cannot start with the value,
// changeSetting puts the old one back. While a hold is on, it changes only a setting
// that needs no restart.
func changeSetting(ctx context.Context, w io.Writer, key, value string) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	change, err := setting.Parse(key, value)
	if err != nil {
		return err
	}
	if err = requireInstalled(); err != nil {
		return err
	}
	if change.Restarts() {
		if err = launch.CheckRestart(StateDir(), core()); err != nil {
			return err
		}
	}
	// The save makes the file a file of the administrators, so another account must not
	// own it before.
	if err = prepareConfig(w, ConfigPath()); err != nil {
		return err
	}
	return change.Apply(ctx, setting.Config{
		Path:         ConfigPath(),
		OpenFirewall: firewallSetter(),
		Save:         saveConfig,
		Restart:      func() error { return restart(ctx, w) },
		Follow: func() {
			on := installation.ConsoleUpdates(ConfigPath())
			launch.Await(ctx, StateDir(), func(s installation.State) bool {
				return s.ConsoleUpdates == on
			})
		},
	})
}

// cancelTimeout is how long a cancel of an update can take. A client waits 60 seconds.
const cancelTimeout = 30 * time.Second

// updaterForClients returns how a client of the Core changes its version. An update
// stops the Core, so it is a process of its own, which update and resume start. They
// return the ID of that process.
func updaterForClients(
	update func(to string, whenIdle bool) (process uint32, err error),
	resume func() (process uint32, err error),
) *installation.Updater {
	return &installation.Updater{
		Check: func() error {
			// The account of the service can lack the rights for an update.
			if err := requireAdministrator(); err != nil {
				return errors.Wrap(
					err,
					"the account of the Core service cannot update it",
				)
			}
			return launch.CheckStart(StateDir(), core())
		},
		Update: update,
		Resume: resume,
		Cancel: cancelUpdate,
	}
}

func cancelUpdate(ctx context.Context) error {
	binary, _, err := installedBinary()
	if err != nil {
		return err
	}
	return launch.CancelUpdate(ctx, binary, cancelTimeout)
}

func requireInstalled() error {
	_, installed, err := installedBinary()
	if err == nil && !installed {
		err = errors.New(
			"the Core service is not installed. Run `synnax service install`",
		)
	}
	return err
}

func saveConfig(data []byte) error {
	info, err := os.Stat(ConfigPath())
	if err != nil {
		return err
	}
	if err = xfs.ReplaceFile(
		ConfigPath(),
		bytes.NewReader(data),
		info.Mode().Perm(),
	); err != nil {
		return err
	}
	return xfs.OwnByAdmins(ConfigPath())
}

// installTool installs the management tool. The Core works without the tool and tries
// again at each start, so installTool only writes a warning to out when that fails.
func installTool(ctx context.Context, out io.Writer, tool manager.Tool) error {
	if err := tool.Update(ctx); err != nil {
		_, err = fmt.Fprintf(
			out,
			"Warning: failed to install the management tool. The Core tries again at "+
				"its next start: %s\n",
			err,
		)
		return err
	}
	return nil
}

// Launch starts the Core service after a change of it, writes each step of the start to
// w, and waits until the Core serves. It starts nothing while a hold is on. Its error
// is marked with ErrPortInUse when another program holds a port of the Core.
func Launch(ctx context.Context, w io.Writer) error {
	return launch.Start(ctx, w, launchConfig())
}

// StateDir returns the state folder of the Core service, which the management tool
// reads.
func StateDir() string { return installation.StateDir() }

func launchConfig() launch.Config {
	return launch.Config{
		Dir:   StateDir(),
		Gate:  core(),
		Start: start,
		Look:  core().Look(),
	}
}

// supportFileNote says who can run the support-file command.
const supportFileNote = " Every user can run the command, and only an administrator " +
	"gets the list of backups."

// readCopies sets what comes from the copies that the Core makes for each user of the
// computer: the log, and the settings when only an administrator can read the config
// file.
func (i *StatusInfo) readCopies() error {
	copies, err := installation.FindCopies(StateDir())
	if err != nil {
		return err
	}
	i.LogCopy = copies.Log
	if copies.Config == "" || !errors.Is(i.ConfigError, fs.ErrPermission) {
		return nil
	}
	if info := readConfigInfo(copies.Config); info.ConfigError == nil {
		info.ConfigPath = i.ConfigPath
		i.configInfo = info
	}
	return nil
}

// supportSources returns where the support file finds the files of the Core. They are
// the copies that each user can read, so the command needs no administrator.
func supportSources(StatusInfo) (installation.SupportFileConfig, error) {
	copies, err := installation.FindCopies(StateDir())
	return installation.SupportFileConfig{
		ConfigPath: copies.Config,
		ReadLog: func(limit int) ([]byte, error) {
			return installation.ReadLog(copies.Log, limit)
		},
		CrashLogPath: copies.CrashLog,
	}, err
}

// hold stops the Core service for the given administrator, and blocks each start until
// startAndWait ends the hold.
func hold(administrator string) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	if err := launch.Hold(StateDir(), administrator, core()); err != nil {
		return err
	}
	return Stop()
}

// CheckHold returns an error while an administrator holds the Core, which must not
// start then.
func CheckHold() error { return launch.CheckHold(StateDir(), core()) }

// Lookup returns the Core service on this host, or false when none is installed.
func Lookup() (installation.Installation, bool, error) {
	binary, installed, err := installedBinary()
	if err != nil || !installed {
		return installation.Installation{}, false, err
	}
	v := viper.New()
	v.SetConfigFile(ConfigPath())
	if err = cmdstart.ReadConfigFile(v); err != nil {
		return installation.Installation{}, false, errors.Wrap(
			err,
			"failed to read service configuration (are you running as administrator?)",
		)
	}
	return installation.Installation{
		Binary: binary,
		Data:   v.GetString(cmdstart.FlagData),
	}, true, nil
}

// CertsDir returns the certificate directory of the Core service on this host, or an
// empty string when none is installed.
func CertsDir() (string, error) {
	if _, installed, err := Lookup(); err != nil || !installed {
		return "", err
	}
	info := readConfigInfo(ConfigPath())
	return info.CertsDir, info.ConfigError
}
