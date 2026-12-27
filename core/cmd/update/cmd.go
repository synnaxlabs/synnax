// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package update provides the commands that update the Core and undo an update.
package update

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/duration"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/cmd/update/internal/codesign"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	flagFile     = "file"
	flagSigned   = "signed"
	flagWhenIdle = "when-idle"
	flagDetached = "detached"
	flagTimeout  = "timeout"
	flagYes      = "yes"
	// toolFile is the value of flagFile for a file that the management tool sends.
	toolFile = "-"
)

// NewCmd returns the command that updates the Core, with the subcommands that list the
// metadata backups, undo an update, and allow a failed update to run again. The command
// downloads releases as cfg sets.
func NewCmd(cfg release.Config) *cobra.Command {
	group := &cobra.Command{
		Use:   "update [version]",
		Short: "Update the Core, or undo an update",
		Long: "Replaces the installed Core with Core <version>, which the command " +
			"downloads from the Synnax releases and checks against its Ed25519 " +
			"and ML-DSA signatures, " +
			"or with the Core binary that --file names. For a Core service, the " +
			"command stops the service, replaces the binary, starts the service, " +
			"and waits until the new Core commits the update. If the new Core " +
			"fails, the command puts the old Core back and starts it. Without a " +
			"service, stop the Core before the update and start it after. Run the " +
			"command as an administrator.\n\nWith --when-idle, the command " +
			"downloads and checks the new Core, and the Core service of Windows and " +
			"macOS installs it once nothing records for 30 seconds. `synnax update " +
			"cancel` ends the wait.\n\nBefore a new version " +
			"first opens the data, the Core backs up its metadata. The subcommands " +
			"list the backups, undo an update, and allow a failed update to run " +
			"again. A backup holds no telemetry. Without --data, the subcommands use " +
			"the data directory of the Core service, if there is one.",
		Example: "sudo synnax update 0.61.0\n" +
			"sudo synnax update --file ./synnax-v0.61.0-linux",
		Args: cobra.MaximumNArgs(1),
	}
	service.AnswerTool(group, runUpdate(cfg))
	group.Flags().String(flagFile, "", "Path of the Core binary to update to")
	group.Flags().Bool(
		flagSigned,
		false,
		"Refuse a --file without the code signature of Synnax (Windows and macOS)",
	)
	group.Flags().Bool(
		flagWhenIdle,
		false,
		"Install the update once nothing records (Windows and macOS)",
	)
	group.Flags().Bool(
		flagDetached,
		false,
		"Show each failure in the management tool, for an update that the Core starts",
	)
	lo.Must0(group.Flags().MarkHidden(flagDetached))
	duration.AddFlag(
		group.Flags(),
		flagTimeout,
		10*time.Minute,
		"How long to wait for the new Core service to commit the update (Linux)",
	)
	group.AddCommand(
		newCancelCmd(),
		newResumeCmd(),
		newUndoCmd(),
		newHistoryCmd(),
		newRetryCmd(),
	)
	customize(group)
	return group
}

// updateFlags are the flags of the update command.
type updateFlags struct {
	file                       string
	signed, whenIdle, detached bool
	timeout                    time.Duration
}

func parseUpdate(c *cobra.Command) (f updateFlags, err error) {
	flags := c.Flags()
	if f.file, err = flags.GetString(flagFile); err != nil {
		return f, err
	}
	if f.signed, err = flags.GetBool(flagSigned); err != nil {
		return f, err
	}
	if f.whenIdle, err = flags.GetBool(flagWhenIdle); err != nil {
		return f, err
	}
	if f.detached, err = flags.GetBool(flagDetached); err != nil {
		return f, err
	}
	f.timeout, err = duration.Parse(flags.Lookup(flagTimeout).Value.String())
	return f, err
}

// runUpdate returns the work of the update command, which downloads releases as cfg
// sets. tool gives the content of the file that the management tool sends, and is nil
// for a person.
func runUpdate(
	cfg release.Config,
) func(c *cobra.Command, args []string, tool io.Reader) error {
	return func(c *cobra.Command, args []string, tool io.Reader) error {
		flags, err := parseUpdate(c)
		if err != nil {
			return err
		}
		switch {
		case len(args) == 1 && flags.file != "":
			return invalid("Give a version or --file, not both.")
		case len(args) == 0 && flags.file == "":
			return c.Help()
		case flags.signed && flags.file == "":
			return invalid("Give --signed only with --file. Each release is signed.")
		// This process has more rights than the tool, so it opens no file for it.
		case tool != nil && flags.file != "" && flags.file != toolFile:
			return invalid("The management tool sends a file, and not its path.")
		}
		c.SilenceUsage = true
		// The update ends with a start of the service, which a hold blocks.
		if err = service.CheckHold(); err != nil {
			return err
		}
		inst, err := lookup(tool != nil)
		if err != nil {
			return err
		}
		u := newUpdater(c.OutOrStdout(), inst, updater.Config{
			Release:  cfg,
			Timeout:  flags.timeout,
			Detached: flags.detached,
		})
		if len(args) == 1 {
			return u.Release(c.Context(), args[0], flags.whenIdle)
		}
		if tool != nil {
			return u.File(c.Context(), updater.File{
				Name:    "The file",
				Content: tool,
				Signed:  true,
			}, flags.whenIdle)
		}
		return updateFromPath(c, u, flags)
	}
}

// updateFromPath updates to the file that a person names.
func updateFromPath(
	c *cobra.Command,
	u updater.Updater,
	flags updateFlags,
) (err error) {
	in, err := os.Open(filepath.Clean(flags.file))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, in.Close()) }()
	return u.File(c.Context(), updater.File{
		Name:    flags.file,
		Content: in,
		Signed:  flags.signed,
	}, flags.whenIdle)
}

func invalid(message string) error {
	return errors.Mark(errors.New(message), validate.ErrValidation)
}

// newUpdater returns the Updater of the Core inst, which writes its steps to w, with
// the rest of its configuration from u.
func newUpdater(
	w io.Writer,
	inst installation.Installation,
	u updater.Config,
) updater.Updater {
	// A restore of the data must not give other users access to it.
	start.DisablePermissionBits()
	u.Installation, u.CheckSignature, u.Out = inst, codesign.Check, w
	if inst.Data != "" {
		u.StateDir = service.StateDir()
		u.Stop, u.Start = service.Stop, service.Launch
		u.FinishUndo = service.FinishUndo
	}
	return updater.New(u)
}

// lookup returns the Core service on this host. Without a service, the Data of the
// result is empty and its Binary is the running binary, unless the caller needs a
// service.
func lookup(needsService bool) (installation.Installation, error) {
	inst, installed, err := service.Lookup()
	if err != nil || installed {
		return inst, err
	}
	if needsService {
		return inst, errors.New("the Core service is not installed")
	}
	exe, err := os.Executable()
	if err != nil {
		return inst, errors.Wrap(err, "failed to get executable path")
	}
	inst.Binary, err = filepath.EvalSymlinks(exe)
	return inst, err
}

// newCancelCmd returns the command that ends the wait of an update.
func newCancelCmd() *cobra.Command {
	cancelCmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel an update that waits",
		Long: "Cancels an update with --when-idle that waits until nothing records, " +
			"and removes its files. The Core keeps running. Run the command as an " +
			"administrator.",
		Example: "sudo synnax update cancel",
		Args:    cobra.NoArgs,
	}
	service.AnswerTool(
		cancelCmd,
		func(c *cobra.Command, _ []string, _ io.Reader) error {
			c.SilenceUsage = true
			inst, err := lookup(false)
			if err != nil {
				return err
			}
			return newUpdater(c.OutOrStdout(), inst, updater.Config{}).Cancel()
		},
	)
	return cancelCmd
}

// newResumeCmd returns the command that installs an update that waits. The Core service
// starts it with --when-idle, and the management tool starts it to end the wait.
func newResumeCmd() *cobra.Command {
	resumeCmd := &cobra.Command{
		Use:    "resume",
		Short:  "Install the update that waits",
		Args:   cobra.NoArgs,
		Hidden: true,
	}
	whenIdle := resumeCmd.Flags().Bool(
		flagWhenIdle,
		false,
		"Do nothing while something records",
	)
	service.AnswerTool(
		resumeCmd,
		func(c *cobra.Command, _ []string, _ io.Reader) error {
			c.SilenceUsage = true
			if err := service.CheckHold(); err != nil {
				return err
			}
			inst, err := lookup(false)
			if err != nil {
				return err
			}
			u := newUpdater(c.OutOrStdout(), inst, updater.Config{})
			err = u.Resume(c.Context(), *whenIdle)
			if *whenIdle {
				// The wait can end after the Core asked for the update.
				return errors.Skip(err, updater.ErrNotWaiting)
			}
			return err
		},
	)
	return resumeCmd
}

// newUndoCmd returns the command that undoes an update.
func newUndoCmd() *cobra.Command {
	undoCmd := &cobra.Command{
		Use:   "undo [backup]",
		Short: "Undo the last update, or go back to an older backup",
		Long: "Puts back the metadata of the newest backup, or of the named one, " +
			"and the Core binary that synnax update replaced when that one belongs " +
			"to the backup. For a Core service, the command stops the service, and " +
			"starts it again with the old Core. Without a service, stop the Core " +
			"first. When the old binary is not on this computer, the command prints " +
			"the Core version to run on the data, and the Core stays stopped. " +
			"When an earlier undo stopped before it finished, an undo with no name " +
			"finishes that undo instead, so it can put back an older backup and " +
			"an older Core version. Telemetry stays. On the old storage " +
			"layout, the telemetry of channels created after the backup moves to an " +
			"orphaned directory in the cesium directory. On the pointer log, it " +
			"stays in place with no channel, and synnax purge lists it. An undo to " +
			"before the update that converted the telemetry files loses the " +
			"telemetry written after that update, so it asks first, and --yes skips " +
			"the question. With no terminal, it stops unless --yes is given.",
		Example: "sudo synnax update undo\n" +
			"synnax update undo 1793000000-0.60.1 --data /mnt/ssd1",
		Args:    cobra.MaximumNArgs(1),
		PreRunE: bindFlags,
	}
	service.AnswerTool(undoCmd, undo)
	addFlags(undoCmd)
	undoCmd.Flags().Bool(
		flagYes,
		false,
		"Undo with no question when the undo loses telemetry",
	)
	return undoCmd
}

// newRetryCmd returns the command that allows a failed update to run again.
func newRetryCmd() *cobra.Command {
	retryCmd := &cobra.Command{
		Use:   "retry",
		Short: "Allow a failed update to run again",
		Long: "After a failed update, the Core refuses to start the version that " +
			"failed. Fix the cause of the failure, then run this command, and the " +
			"version updates the data again at its next start.",
		Example: "synnax update retry --data /mnt/ssd1",
		Args:    cobra.NoArgs,
		PreRunE: bindFlags,
	}
	service.AnswerTool(
		retryCmd,
		func(c *cobra.Command, _ []string, tool io.Reader) error {
			c.SilenceUsage = true
			inst, dir, err := toUndo(tool != nil)
			if err != nil {
				return err
			}
			return newUpdater(c.OutOrStdout(), inst, updater.Config{}).
				Retry(opener(dir, tool))
		},
	)
	addFlags(retryCmd)
	return retryCmd
}

// newHistoryCmd returns the command that lists the metadata backups.
func newHistoryCmd() *cobra.Command {
	historyCmd := &cobra.Command{
		Use:     "history",
		Short:   "List the backups that can undo an update",
		Long:    "Lists the metadata backups in the data directory, oldest first.",
		Example: "synnax update history --data /mnt/ssd1",
		Args:    cobra.NoArgs,
		PreRunE: bindFlags,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			return withLoggedBackups(dir, func(b *storage.Backups) error {
				return history(cmd.OutOrStdout(), b)
			})
		},
	}
	addFlags(historyCmd)
	return historyCmd
}

func bindFlags(cmd *cobra.Command, _ []string) error {
	return viper.BindPFlags(cmd.Flags())
}

// undo is the work of the undo command. For the management tool, it always undoes an
// update of the Core service, and follows no setting of the user.
func undo(c *cobra.Command, args []string, tool io.Reader) error {
	c.SilenceUsage = true
	// Only the flag skips the question, never an environment variable or a
	// configuration file.
	yes, err := c.Flags().GetBool(flagYes)
	if err != nil {
		return err
	}
	inst, dir, err := toUndo(tool != nil)
	if err != nil {
		return err
	}
	if inst.Data != "" {
		if err = service.CheckHold(); err != nil {
			return errors.Wrap(
				err,
				"an undo starts the Core again, which a hold blocks. Run `synnax "+
					"service start` as an administrator to end the hold, and undo "+
					"again. Cause",
			)
		}
	}
	w := c.OutOrStdout()
	request := updater.Undo{
		Open:    opener(dir, tool),
		Confirm: func() error { return confirmLoss(c.InOrStdin(), w, yes) },
	}
	if len(args) == 1 {
		request.Backup = args[0]
	}
	return newUpdater(w, inst, updater.Config{}).Undo(c.Context(), request)
}

// opener returns what runs a function on the backups of the data in dir. It logs for a
// person, for whom tool is nil.
func opener(dir string, tool io.Reader) func(func(*storage.Backups) error) error {
	return func(f func(*storage.Backups) error) error {
		if tool != nil {
			return withBackups(alamos.Instrumentation{}, dir, f)
		}
		return withLoggedBackups(dir, f)
	}
}

// toUndo returns the data directory of an undo or a retry, and the Core that uses it.
// The Core is empty when the data belongs to no Core of this host.
func toUndo(needsService bool) (inst installation.Installation, dir string, err error) {
	if !needsService {
		if dir, err = service.DataDir(); err != nil {
			return inst, "", err
		}
	}
	inst, err = lookup(needsService)
	switch {
	case needsService:
		return inst, filepath.Clean(inst.Data), err
	// A user who cannot read the config of the service cannot open its data either, so
	// dir holds other data.
	case errors.Is(err, fs.ErrPermission),
		err == nil && inst.Data != "" && filepath.Clean(inst.Data) != dir:
		return installation.Installation{}, dir, nil
	default:
		return inst, dir, err
	}
}

// confirmLoss warns that the undo loses the telemetry written after the update that
// converted the telemetry files, and asks to go on. It returns an error that names
// --yes when the answer is not yes, when there is no answer, or when in is a file that
// is not a terminal. With yes, it only warns.
func confirmLoss(in io.Reader, w io.Writer, yes bool) error {
	if _, err := fmt.Fprintln(
		w,
		"This undo goes back to before the update that converted the telemetry files.\n"+
			"The telemetry written after that update is lost: the Core of the backup "+
			"does not read it, and the undo moves its files aside with the suffix "+
			".undone.",
	); err != nil || yes {
		return err
	}
	stopped := errors.New(
		"stopped the undo. To undo anyway, run the command again with --yes",
	)
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return stopped
		}
	}
	if _, err := fmt.Fprint(w, "Undo anyway? [y/N] "); err != nil {
		return err
	}
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		return stopped
	}
	return nil
}

func history(w io.Writer, backups *storage.Backups) error {
	all, err := backups.List()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		_, err = fmt.Fprintln(w, "There are no backups.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err = fmt.Fprintln(tw, "BACKUP\tTAKEN\tCORE VERSION"); err != nil {
		return err
	}
	for _, b := range all {
		if _, err = fmt.Fprintf(
			tw,
			"%s\t%s\t%s\n",
			b.Name,
			b.Time.Local().Format(time.DateTime),
			b.Version,
		); err != nil {
			return err
		}
	}
	if err = tw.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(
		w,
		"\nTo undo the last update, run synnax update undo. To go back to an older "+
			"backup, run synnax update undo <backup>.",
	)
	return err
}
