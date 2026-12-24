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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setup"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	pkgcert "github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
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
	setupCmd := newSetupCmd()
	statusCmd := newStatusCmd()
	group.AddCommand(
		installCmd,
		uninstallCmd,
		startCmd,
		stopCmd,
		restartCmd,
		setCmd,
		setupCmd,
		statusCmd,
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
		Example: "synnax service install --listen localhost:9090 --insecure",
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
			if err = hold(); err != nil {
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
			"ready. The command does nothing while a stop with --hold is on. When the " +
			"Core does not start again, the command returns the cause as an error, " +
			"and any user can try `synnax service start`.",
		Args: cobra.NoArgs,
		RunE: runRestart,
	}
}

func newSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <setting> <value>",
		Short: "Change a setting of the Core service",
		Long: "Changes a setting in " + ConfigPath() + " and restarts the Core with " +
			"it. The one setting is port, the port of the Core. The command refuses a " +
			"port that the Core cannot use. When the Core does not start with the new " +
			"port, the command puts the old one back. It does nothing while a stop " +
			"with --hold is on.",
		Example: "synnax service set port 9091",
		Args:    cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			c.SilenceUsage = true
			err := changeSetting(c.Context(), c.OutOrStdout(), args[0], args[1])
			if err != nil {
				return err
			}
			c.Printf("Changed %s to %s and restarted %s.\n", args[0], args[1], name)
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
			"data directory. The Core must run. Run the command as an administrator. " +
			"It asks for the password. With no terminal, it reads the password from " +
			"the standard input.",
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
	// A person can delete the line from the file.
	viper.SetDefault(cmdstart.FlagUsername, cmdstart.DefaultUsername)
	viper.SetConfigFile(ConfigPath())
	if err := viper.ReadInConfig(); err != nil {
		return errors.Wrap(err, "failed to read service configuration")
	}
	username := viper.GetString(cmdstart.FlagUsername)
	if err := setup.Finish(c.Context(), setup.Config{
		StateDir: StateDir(),
		DataDir:  viper.GetString(cmdstart.FlagData),
		Username: username,
		TrustAnchorsPEM: func() ([]byte, error) {
			l, err := pkgcert.NewLoader(
				cert.BuildLoaderConfig(alamos.Instrumentation{}),
			)
			if err != nil {
				return nil, err
			}
			return l.TrustAnchorsPEM()
		},
	}, func() (string, error) { return readPassword(c, username, tool) }); err != nil {
		return err
	}
	c.Printf(
		"Set the password of the user %s. Log in to the Console with it.\n",
		username,
	)
	return nil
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
			"stopped, its addresses, and the tasks and clients that save data now. An " +
			"administrator also sees its configuration and its last warnings and " +
			"errors.",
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
