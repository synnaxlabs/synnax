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
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setup"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"golang.org/x/term"
)

const flagHold = "hold"

// NewCmd returns the command group that manages the Core as a service of the operating
// system.
func NewCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "service",
		Short: "Manage the Core as a " + system + " service",
		Long: "Installs, uninstalls, starts, stops, restarts, and shows the Core as a " +
			system + " service. The service runs with no user logged in, starts when the " +
			"computer starts, and starts again after a failure.",
		Args: cobra.NoArgs,
	}
	installCmd := newInstallCmd()
	uninstallCmd := newUninstallCmd()
	startCmd := newStartCmd()
	stopCmd := newStopCmd()
	restartCmd := newRestartCmd()
	setCmd := newSetCmd()
	moveCmd := newMoveCmd()
	setupCmd := newSetupCmd()
	keepPasswordCmd := newKeepPasswordCmd()
	statusCmd := newStatusCmd()
	logCmd := newLogCmd()
	supportFileCmd := newSupportFileCmd()
	findDataCmd := newFindDataCmd()
	sendDataCmd := newSendDataCmd()
	useDataCmd := newUseDataCmd()
	group.AddCommand(
		installCmd,
		uninstallCmd,
		startCmd,
		stopCmd,
		restartCmd,
		setCmd,
		moveCmd,
		setupCmd,
		keepPasswordCmd,
		statusCmd,
		logCmd,
		supportFileCmd,
		findDataCmd,
		sendDataCmd,
		useDataCmd,
	)
	customize(group, installCmd, startCmd, stopCmd, restartCmd, setCmd)
	return group
}

func newInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install [flags]",
		Short: "Install the Core as a " + system + " service",
		Long: "Installs the Core as a " + system + " service. Run the command as an " +
			"administrator. It writes the start flags to " + ConfigPath() + ", where " +
			"you can change them later. It keeps a config file that exists.",
		Example: "synnax service install --encrypt",
		Args:    cobra.NoArgs,
		PreRunE: syncFlagsToViper,
		RunE: func(c *cobra.Command, _ []string) error {
			c.SilenceUsage = true
			if err := install(c.Context(), c.OutOrStderr()); err != nil {
				return err
			}
			c.Printf("Installed service %s.\n", name)
			c.Printf("Configuration saved to: %s\n", ConfigPath())
			c.Printf("Use `synnax service start` to start %s.\n", name)
			return nil
		},
	}
	cmdstart.AddFlags(cmd)
	cmd.Flags().Bool(
		flagEncrypt,
		false,
		"Encrypt connections with a certificate that the Core makes, and let only "+
			"programs on this computer connect. `synnax service set networks all` "+
			"lets other computers connect",
	)
	cmd.MarkFlagsMutuallyExclusive(flagEncrypt, cmdstart.FlagInsecure)
	cmd.MarkFlagsMutuallyExclusive(flagEncrypt, cert.FlagAutoCert)
	return cmd
}

func newUninstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall the Core service",
		Long: "Uninstalls the Core service. The config file, the data, and the logs " +
			"stay.",
		Args: cobra.NoArgs,
	}
	AnswerTool(cmd, func(c *cobra.Command, _ []string, _ io.Reader) error {
		c.SilenceUsage = true
		if err := uninstall(c.Context(), c.OutOrStderr()); err != nil {
			return err
		}
		c.Printf("Uninstalled service %s.\n", name)
		return nil
	})
	return cmd
}

func newStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start the Core service",
		Long: "Starts the Core service, prints each step of the start, and waits until " +
			"the Core is ready. When the Core stops first, the command returns the " +
			"cause as an error. Started by an administrator, it ends a stop with " +
			"--hold.",
		Args: cobra.NoArgs,
		RunE: runStart,
	}
}

func newStopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the Core service",
		Long: "Stops the Core service and waits until the Core exits. With --hold, " +
			"nobody but an administrator can start the Core again, and it does not " +
			"start when the computer starts. `synnax service start` ends the hold.",
		Example: "synnax service stop --hold",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			held, err := c.Flags().GetBool(flagHold)
			if err != nil {
				return err
			}
			if !held {
				return runStop(c, args)
			}
			c.SilenceUsage = true
			administrator, err := launch.Administrator()
			if err != nil {
				return err
			}
			if err = hold(administrator); err != nil {
				return err
			}
			c.Printf(
				"%s stopped. Only an administrator can start it, with "+
					"`synnax service start`.\n",
				name,
			)
			return nil
		},
	}
	cmd.Flags().Bool(
		flagHold,
		false,
		"Block each start of the Core until an administrator starts it",
	)
	return cmd
}

func newRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart the Core service",
		Long: "Stops the Core service, starts it again, and waits until the Core is " +
			"ready. Every user can run the command. It does nothing during an update " +
			"or while a stop with --hold is on. When the Core does not start again, " +
			"the command returns the cause as an error, and any user can try " +
			"`synnax service start`.",
		Args: cobra.NoArgs,
		RunE: runRestart,
	}
}

func newSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <setting> <value> [<setting> <value>...]",
		Short: "Change settings of the Core service",
		Long: "Changes settings in " + ConfigPath() + ". The settings are:\n\n" +
			"  port                  The port of the Core.\n" +
			"  encryption            on or off. With on, clients on other computers must " +
			"use TLS.\n" +
			"  networks              Which other computers can connect: none, all, or the " +
			"ones on one network, such as 192.168.1.0/24." + networksNote + "\n" +
			"  disk-reserve          The free space in megabytes below which the Core " +
			"saves no data, or default.\n" +
			"  compression           on or off. With off, new telemetry stays uncompressed " +
			"on the disk.\n" +
			"  background-disk-rate  The most megabytes a second that the background " +
			"work on stored telemetry reads, or default.\n" +
			"  driver                on or off. With off, the Core starts no built-in " +
			"Driver.\n" +
			"  verbose               on or off. With on, the log has more detail.\n" +
			"  console-updates       on or off. With on, an administrator can update the " +
			"Core from the Console, over an encrypted connection.\n\n" +
			"A change of console-updates applies at once. The other changes restart " +
			"the Core, one time for all of them. The command changes nothing when the " +
			"Core cannot use one of the values. When the Core does not start with the " +
			"new values, the command puts the old ones back. While a stop with --hold " +
			"is on, it changes only console-updates.",
		Example: "synnax service set port 9091\n" +
			"synnax service set encryption on networks 192.168.1.0/24",
		Args: cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			c.SilenceUsage = true
			changes, err := setting.Parse(args)
			if err != nil {
				return err
			}
			if err = changeSettings(c.Context(), c.OutOrStdout(), changes); err != nil {
				return err
			}
			c.Printf("%s has %s.\n", name, changes)
			return nil
		},
	}
}

func newSetupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Set the first password of the Core service",
		Long: "Replaces the password that a new Core made with one that you choose, and " +
			"deletes the file that held it, " + cmdstart.RootPasswordFilename + " in the " +
			"data directory. The same holds for the shared password that came with the " +
			"data of a Core up to 0.62. The Core must run. Run the command as an " +
			"administrator. It asks for the password. With no terminal, it reads the " +
			"password from the standard input.",
		Args: cobra.NoArgs,
	}
	AnswerTool(cmd, runSetup)
	return cmd
}

// runSetup finishes the first setup with the password that the management tool sends,
// or that the person types when tool is nil.
func runSetup(c *cobra.Command, _ []string, tool io.Reader) error {
	c.SilenceUsage = true
	if err := requireAdministrator(); err != nil {
		return err
	}
	if err := requireInstalled(); err != nil {
		return err
	}
	cfg, err := setup.ReadConfig(ConfigPath(), StateDir())
	if err != nil {
		return err
	}
	if err = setup.Finish(c.Context(), cfg, func() (string, error) {
		return readPassword(c, cfg.Username, tool)
	}); err != nil {
		return err
	}
	c.Printf(
		"Set the password of the user %s. Log in to the Console with it.\n",
		cfg.Username,
	)
	return nil
}

func newKeepPasswordCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keep-password",
		Short: "Keep the shared password that came with the data of an older Core",
		Long: "Keeps the password that every Core up to 0.62 had, and ends the question " +
			"for another one. Everyone who knows Synnax can know that password, so use " +
			"`synnax service setup` to choose your own.",
		Args:   cobra.NoArgs,
		Hidden: true,
	}
	AnswerTool(cmd, func(c *cobra.Command, _ []string, _ io.Reader) error {
		c.SilenceUsage = true
		if err := requireAdministrator(); err != nil {
			return err
		}
		if err := requireInstalled(); err != nil {
			return err
		}
		cfg, err := setup.ReadConfig(ConfigPath(), StateDir())
		if err != nil {
			return err
		}
		if err = setup.Keep(cfg); err != nil {
			return err
		}
		launch.Await(c.Context(), StateDir(), func(s installation.State) bool {
			return s.Setup == nil
		})
		if err = installation.RemoveSetup(StateDir()); err != nil {
			return err
		}
		c.Printf("The user %s keeps its password.\n", cfg.Username)
		return nil
	})
	return cmd
}

func readPassword(c *cobra.Command, username string, tool io.Reader) (string, error) {
	if tool != nil {
		return setup.ReadPassword(tool)
	}
	in := c.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return setup.Prompt(c.ErrOrStderr(), username, func() ([]byte, error) {
			return term.ReadPassword(int(f.Fd()))
		})
	}
	return setup.ReadPassword(in)
}

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the status of the Core service",
		Long: "Shows whether the service is installed and running, why the Core " +
			"stopped, its last warnings and errors, its configuration, its " +
			"addresses, and the tasks and clients that save data now. Every user can " +
			"run the command.",
		Args: cobra.NoArgs,
		RunE: runStatus,
	}
}

// syncFlagsToViper gives viper the flags of the install command, with the folders of
// the service as the defaults of the paths.
func syncFlagsToViper(cmd *cobra.Command, _ []string) error {
	if err := viper.BindPFlags(cmd.Flags()); err != nil {
		return err
	}
	viper.SetDefault(cmdstart.FlagData, filepath.Join(ConfigDir(), "data"))
	viper.SetDefault(
		instrumentation.FlagLogFilePath,
		filepath.Join(ConfigDir(), "logs", "synnax.log"),
	)
	viper.SetDefault(cert.FlagCertsDir, filepath.Join(ConfigDir(), "certs"))
	return nil
}
