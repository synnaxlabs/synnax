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
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/duration"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	flagFile    = "file"
	flagTimeout = "timeout"
	flagYes     = "yes"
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
			"and waits until the new Core commits the update. If the new Core fails " +
			"and undoes the update, the command puts the old Core back and starts " +
			"it. Without a service, stop the Core before the update and start it " +
			"after. Run the command as an administrator.\n\nBefore a new version " +
			"first opens the data, the Core backs up its metadata. The subcommands " +
			"list the backups, undo an update, and allow a failed update to run " +
			"again. A backup holds no telemetry. Without --data, the subcommands use " +
			"the data directory of the Core service, if there is one.",
		Example: "sudo synnax update 0.61.0\n" +
			"sudo synnax update --file ./synnax-v0.61.0-linux",
		Args: cobra.MaximumNArgs(1),
		RunE: runUpdate(cfg),
	}
	group.Flags().String(flagFile, "", "Path of the Core binary to update to")
	duration.AddFlag(
		group.Flags(),
		flagTimeout,
		10*time.Minute,
		"How long to wait for the new Core service to commit the update",
	)
	group.AddCommand(newUndoCmd(), newHistoryCmd(), newRetryCmd())
	return group
}

// runUpdate returns the RunE of the update command, which downloads releases as cfg
// sets.
func runUpdate(cfg release.Config) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		file, err := cmd.Flags().GetString(flagFile)
		if err != nil {
			return err
		}
		timeout, err := duration.Parse(cmd.Flags().Lookup(flagTimeout).Value.String())
		if err != nil {
			return err
		}
		ctx, w := cmd.Context(), cmd.OutOrStdout()
		if len(args) == 1 && file != "" {
			return errors.Mark(
				errors.New("Give a version or --file, not both."),
				validate.ErrValidation,
			)
		}
		if len(args) == 0 && file == "" {
			return cmd.Help()
		}
		cmd.SilenceUsage = true
		// The update ends with a start of the service, which a hold blocks.
		if err = service.CheckHold(); err != nil {
			return err
		}
		if file != "" {
			return fromFile(ctx, w, file, timeout)
		}
		return fromRelease(ctx, w, cfg, args[0], timeout)
	}
}

// newUndoCmd returns the command that undoes an update.
func newUndoCmd() *cobra.Command {
	undoCmd := &cobra.Command{
		Use:   "undo [backup]",
		Short: "Undo the last update, or go back to an older backup",
		Long: "Puts back the metadata of the newest backup, or of the named one, " +
			"and prints the Core version to run on the data. Stop the Core first. " +
			"When an earlier undo stopped before it finished, an undo with no name " +
			"finishes that undo instead, so it can put back an older backup and " +
			"print an older Core version. Telemetry stays. On the old storage " +
			"layout, the telemetry of channels created after the backup moves to an " +
			"orphaned directory in the cesium directory. On the pointer log, it " +
			"stays in place with no channel, and synnax purge lists it. When the binary that synnax update replaced is " +
			"the Core version to run, the command puts it back. An undo to before " +
			"the update that converted the telemetry files loses the telemetry " +
			"written after that update, so it asks first, and --yes skips the " +
			"question. With no terminal, it stops unless --yes is given.",
		Example: "synnax update undo --data /mnt/ssd1\n" +
			"synnax update undo 1793000000-0.60.1 --data /mnt/ssd1",
		Args:    cobra.MaximumNArgs(1),
		PreRunE: bindFlags,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			// Only the flag skips the question, never an environment variable or a
			// configuration file.
			yes, err := cmd.Flags().GetBool(flagYes)
			if err != nil {
				return err
			}
			return undo(
				cmd.Context(),
				cmd.InOrStdin(),
				cmd.OutOrStdout(),
				dir,
				yes,
				args,
			)
		},
	}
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
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			return withLoggedBackups(dir, func(b *storage.Backups) error {
				failed, err := b.Retry()
				if err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), fmt.Sprintf(
					"Core %s updates the data again at its next start.",
					failed,
				))
			})
		},
	}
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

func undo(
	ctx context.Context,
	in io.Reader,
	w io.Writer,
	dir string,
	yes bool,
	args []string,
) error {
	inst, installed, err := installation()
	// A user who cannot read the config of the service cannot open its data either, so
	// dir holds other data.
	closed := errors.Is(err, fs.ErrPermission)
	if err != nil && !closed {
		return err
	}
	// Without a Core service, or with one that uses dir, the binary belongs to dir.
	owned := !closed && (!installed || filepath.Clean(inst.Data) == dir)
	if owned && installed {
		// An undo can put back a Core from before there were holds, and no command of
		// that Core can end one.
		if err = service.CheckHold(); err != nil {
			return errors.Wrap(
				err,
				"an undo needs a Core that is stopped without a hold. Run `synnax "+
					"service start` as an administrator, then `synnax service stop`, "+
					"and undo again. Cause",
			)
		}
	}
	var (
		res storage.Restored
		// restored tells that the data is back at res.Backup, and undone holds
		// ErrUndone when an earlier undo put it there.
		restored bool
		undone   error
	)
	if err = withLoggedBackups(dir, func(b *storage.Backups) (err error) {
		if err = confirmUndo(in, w, b, yes, args); err != nil {
			return err
		}
		if res, err = restore(b, args); errors.Is(err, storage.ErrUndone) {
			undone, err = err, nil
		}
		restored = err == nil
		return err
	}); err != nil {
		if restored {
			return errors.Wrapf(
				err,
				"restored backup %s, but did not put back its Core. %s Cause",
				res.Backup.Name,
				coreToRun(res.Backup),
			)
		}
		return err
	}
	if undone != nil && !owned {
		return undone
	}
	if undone != nil {
		// The data is back, but the binary of the update may still be in place.
		return putBackUndone(ctx, w, inst.Binary, res.Backup.Version, undone)
	}
	out := &errWriter{w: w}
	err = finishUndo(ctx, out, inst.Binary, owned, res)
	return errors.Combine(err, out.err)
}

// finishUndo puts back the Core of the restored backup in res when owned tells that
// binary belongs to the restored data. It writes its output to w.
func finishUndo(
	ctx context.Context,
	w io.Writer,
	binary string,
	owned bool,
	res storage.Restored,
) error {
	lines := []string{fmt.Sprintf("Restored backup %s.", res.Backup.Name)}
	if res.OrphanedDir != "" {
		lines = append(lines, fmt.Sprintf(
			"Moved the telemetry of channels created after the backup to %s.",
			res.OrphanedDir,
		))
	}
	if err := printLines(w, lines...); err != nil {
		return err
	}
	run := coreToRun(res.Backup)
	if !owned {
		return printLines(w, run)
	}
	back, err := putBackFor(ctx, binary, res.Backup.Version)
	if err != nil {
		return errors.Combine(
			errors.Wrapf(err, "failed to put back the binary at %s", binary),
			printLines(w, run),
		)
	}
	if back != "" {
		return finishPutBack(ctx, w, binary, back)
	}
	return printLines(w, run)
}

// finishPutBack ends an undo that put Core v back at binary.
func finishPutBack(ctx context.Context, w io.Writer, binary, v string) error {
	if err := printLines(
		w,
		fmt.Sprintf("Put back Core %s at %s. Start the Core.", v, binary),
	); err != nil {
		return err
	}
	return errors.Wrap(
		service.FinishUndo(ctx, w, v),
		"failed to remove the management tool",
	)
}

// confirmUndo asks to go on when the restore of the backup that args names, or of the
// backup that an undo with no name restores, loses telemetry. It asks nothing when an
// earlier undo already restored the newest backup, and leaves that case to the restore.
func confirmUndo(
	in io.Reader,
	w io.Writer,
	backups *storage.Backups,
	yes bool,
	args []string,
) error {
	var name string
	if len(args) == 1 {
		name = args[0]
	} else {
		var err error
		if name, err = backups.NextUndo(); errors.Is(err, storage.ErrUndone) {
			return nil
		} else if err != nil {
			return err
		}
	}
	lost, err := backups.LosesTelemetry(name)
	if err != nil || !lost {
		return err
	}
	return confirmLoss(in, w, yes)
}

// confirmLoss warns that the undo loses the telemetry written after the update that
// converted the telemetry files, and asks to go on. It returns an error that names
// --yes when the answer is not yes, when there is no answer, or when in is a file that
// is not a terminal. With yes, it only warns.
func confirmLoss(in io.Reader, w io.Writer, yes bool) error {
	if err := printLines(
		w,
		"This undo goes back to before the update that converted the telemetry files.",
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

// restore restores the backup that args names, or undoes the last update when it names
// none.
func restore(backups *storage.Backups, args []string) (storage.Restored, error) {
	if len(args) == 0 {
		return backups.Undo()
	}
	res, err := backups.Restore(args[0])
	return res, errors.Wrapf(err, "failed to restore backup %s", args[0])
}

// coreToRun tells which Core opens the data after a restore of b.
func coreToRun(b storage.Backup) string {
	if b.Version == storage.UnknownVersion {
		return "The backup does not record its Core version. Run the Core version " +
			"that ran on the data before the update."
	}
	return fmt.Sprintf("Run Core %s on the data.", b.Version)
}

// putBackUndone puts back the binary that an undone update replaced, as putBackFor does
// for a backup of Core v. Without such a binary, it returns undone.
func putBackUndone(
	ctx context.Context,
	w io.Writer,
	binary, v string,
	undone error,
) error {
	back, err := putBackFor(ctx, binary, v)
	if err != nil || back == "" {
		return errors.Combine(undone, err)
	}
	if err = printLines(w, "The Core already undid the update."); err != nil {
		return err
	}
	return finishPutBack(ctx, w, binary, back)
}

// putBackFor swaps binary with the binary that an update replaced, when that binary is
// Core version v of a restored backup. For a backup with no version, that binary must
// be older than binary. putBackFor returns the version it put back, or an empty string
// when it put back nothing.
func putBackFor(ctx context.Context, binary, v string) (string, error) {
	if v == storage.UnknownVersion {
		old, err := oldVersion(ctx, binary)
		if err != nil || old == "" {
			return "", err
		}
		current, err := binaryVersion(ctx, binary)
		if err != nil || version.Compare(old, current) >= 0 {
			return "", err
		}
		v = old
	}
	putBack, err := putBackOld(ctx, binary, v)
	if err != nil || !putBack {
		return "", err
	}
	return v, nil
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
