// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package repair provides the command that repairs the stored data that a Core refuses
// to open.
package repair

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// longText is the help text of the command.
const longText = "" +
	"Settles a Core that refuses its data because the telemetry files belong to a " +
	"database other than the one that the metadata store records. Pass --adopt or " +
	"--convert. Each says what it keeps, then asks before it writes, and changes " +
	"nothing when the two agree. Stop the Core first. Without --data, the command " +
	"uses the data directory of the Core service, if there is one. Without a " +
	"terminal, pass --yes.\n\n" +
	"--adopt keeps every telemetry file. Use it after a lost or restored metadata " +
	"store, or after a start on another telemetry directory. Do not use it after " +
	"an undo of the update that converted the files: the database then lacks the " +
	"telemetry that the older Core wrote after the undo.\n\n" +
	"--convert goes back to the old files. Use it after an undo of the update " +
	"that converted the files. It moves the files of the new storage layout " +
	"aside, and the next start converts the old files again. The database then " +
	"lacks the telemetry written between the update and the undo."

// NewCmd returns the command that settles a mismatch of the telemetry files of a Core
// and its metadata store.
func NewCmd() *cobra.Command {
	// Only the flags set these, never an environment variable or a configuration file:
	// they choose what to write and skip the question.
	var yes, adopts, converts bool
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "Repair stored data that the Core refuses to open",
		Long:  longText,
		Example: "synnax repair --adopt --data /mnt/ssd1\n" +
			"synnax repair --convert --data /mnt/ssd1 --yes",
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if adopts == converts {
				return errOneWay
			}
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			ctx, in, w := cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout()
			return service.AsOwner(dir, func() error {
				if adopts {
					return adopt(ctx, in, w, yes, dir)
				}
				return convert(in, w, yes, dir)
			})
		},
	}
	start.AddDataFlag(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "Repair without asking")
	cmd.Flags().BoolVar(
		&adopts,
		"adopt",
		false,
		"Keep the telemetry files, and record their database in the metadata store",
	)
	cmd.Flags().BoolVar(
		&converts,
		"convert",
		false,
		"Move the files of the new storage layout aside, so the next start converts "+
			"the old files again",
	)
	return cmd
}

// errOneWay refuses a repair with neither --adopt nor --convert, or with both.
var errOneWay = errors.Wrap(
	validate.ErrValidation,
	"give --adopt or --convert: --adopt keeps the files of the new storage layout, "+
		"and --convert moves them aside",
)

// errNoTerminal refuses a change that no terminal can confirm and no --yes allows.
var errNoTerminal = errors.Wrap(
	validate.ErrValidation,
	"no terminal to confirm: run the command again with --yes",
)

// errNoAnswer refuses a change when the input ends before an answer, as /dev/null
// does.
var errNoAnswer = errors.Wrap(
	validate.ErrValidation,
	"the input ended with no answer: answer on a terminal, or run the command again "+
		"with --yes",
)

// mismatchText says why the Core refuses the data that adopt and convert settle.
const mismatchText = "The telemetry files belong to a database other than the one " +
	"that the metadata store\nrecords.\n\n"

// adopt makes the metadata store of the data directory dir record the database of the
// telemetry files. It asks as settle does.
func adopt(ctx context.Context, in io.Reader, w io.Writer, yes bool, dir string) error {
	return settle(
		in,
		w,
		yes,
		mismatchText+
			"--adopt keeps every telemetry file, and records their database in the "+
			"metadata\nstore. After an undo of the update that converted the files, "+
			"the database then lacks\nthe telemetry that the older Core wrote.\n"+
			"--convert would keep that telemetry, and move the files of the new "+
			"storage layout\naside.\n",
		"Keep the telemetry files?",
		func(ok func() bool) (string, error) {
			if err := storage.Adopt(ctx, ok, layerConfig(dir)); err != nil {
				return "", err
			}
			return "Adopted the telemetry files. The metadata store records their " +
				"database now.", nil
		},
	)
}

// convert moves aside the files of the new storage layout in the data directory dir,
// so the next start converts the old files again. It asks as settle does.
func convert(in io.Reader, w io.Writer, yes bool, dir string) error {
	return settle(
		in,
		w,
		yes,
		mismatchText+
			"--convert moves the files of the new storage layout aside, and the next "+
			"start converts\nthe old files again. The database then lacks the "+
			"telemetry in the files that it moves.\n"+
			"--adopt would keep that telemetry, but not the telemetry that an older "+
			"Core wrote\nafter an undo of the update that converted the files.\n",
		"Move the files aside?",
		func(ok func() bool) (string, error) {
			suffix, err := storage.MoveAside(ok, layerConfig(dir))
			if err != nil {
				return "", err
			}
			return "Moved the files of the new storage layout aside, with the suffix " +
				suffix + ".\nThe next start that opens the data converts the old " +
				"files again.", nil
		},
	)
}

// layerConfig returns the configuration of the data directory dir for this Core.
func layerConfig(dir string) storage.LayerConfig {
	return storage.LayerConfig{Dirname: dir, Version: version.Get()}
}

// settle runs act. Once act finds that it has something to change, it calls its
// argument, and settle writes effect to w and asks question as confirm does. settle
// then writes the line that act returns, or that nothing changed.
func settle(
	in io.Reader,
	w io.Writer,
	yes bool,
	effect, question string,
	act func(ok func() bool) (string, error),
) error {
	var (
		agreed bool
		asked  error
	)
	done, err := act(func() bool {
		if _, asked = fmt.Fprint(w, effect); asked != nil {
			return false
		}
		agreed, asked = confirm(in, w, yes, question)
		return agreed
	})
	if err = errors.Join(err, asked); err != nil {
		return err
	}
	if !agreed {
		done = "Changed nothing."
	}
	_, err = fmt.Fprintln(w, "\n"+done)
	return err
}

// confirm reports whether to go on: when yes is true, or when the answer to question
// that it reads from in is yes. It refuses a file that is not a terminal.
func confirm(in io.Reader, w io.Writer, yes bool, question string) (bool, error) {
	switch {
	case yes:
		return true, nil
	case !terminal(in):
		return false, errNoTerminal
	}
	return ask(in, w, question)
}

// terminal reports whether in can answer the question: a file only when it is a
// terminal, and any other reader.
func terminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return true
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ask asks question on w, and reports whether the answer that it reads from in is yes.
// It refuses an input that ends with no answer.
func ask(in io.Reader, w io.Writer, question string) (bool, error) {
	if _, err := fmt.Fprint(w, "\n"+question+" [y/N] "); err != nil {
		return false, err
	}
	answer, err := bufio.NewReader(in).ReadString('\n')
	if errors.Is(err, io.EOF) && answer == "" {
		return false, errNoAnswer
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
