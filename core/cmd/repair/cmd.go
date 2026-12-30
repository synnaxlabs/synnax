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
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// longText is the help text of the command.
const longText = "" +
	"Repairs the stored data that a Core refuses to open. Stop the Core first. " +
	"Without --data, the command uses the data directory of the Core service, if " +
	"there is one. Each way says what it keeps, then asks before it writes. Without " +
	"a terminal, pass --yes.\n\n" +
	"With no flag, the command finds the damage of the telemetry files, such as " +
	"bad frames of the storage log, a record that breaks a rule, or a part of a " +
	"checkpoint that does not read, lists the data that it rebuilds and the data " +
	"that is lost, then asks. When no damage comes before a record that breaks a " +
	"rule, it skips only a Seal, which closes a segment file and holds no " +
	"sample, and fails on any other. It also repairs a part that does not read " +
	"when the Core can start. It sets aside each file that it cannot use, and " +
	"deletes none. It refuses while an update of the data did not commit. A " +
	"start of the Core makes the same repair without a question, unless a record " +
	"breaks a rule with no damage before it, or the heads and logs of the " +
	"storage log are all lost.\n\n" +
	"Pass --adopt or --convert when the telemetry files belong to a database other " +
	"than the one that the metadata store records. Each changes nothing when the " +
	"two agree.\n\n" +
	"--adopt keeps every telemetry file. Use it after a lost or restored metadata " +
	"store, or after a start on another telemetry directory. Do not use it after " +
	"an undo of the update that converted the files: the database then lacks the " +
	"telemetry that the older Core wrote after the undo.\n\n" +
	"--convert goes back to the old files. Use it after an undo of the update " +
	"that converted the files. It moves the files of the new storage layout " +
	"aside, and the next start converts the old files again. The database then " +
	"lacks the telemetry written between the update and the undo."

// NewCmd returns the command that repairs the stored data that a Core refuses to open:
// damaged telemetry files, or telemetry files of another database.
func NewCmd() *cobra.Command {
	// Only the flags set these, never an environment variable or a configuration file:
	// they choose what to write and skip the question.
	var yes, adopts, converts bool
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "Repair stored data that the Core refuses to open",
		Long:  longText,
		Example: "synnax repair --data /mnt/ssd1\n" +
			"synnax repair --adopt --data /mnt/ssd1\n" +
			"synnax repair --convert --data /mnt/ssd1 --yes",
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if adopts && converts {
				return errBothWays
			}
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			ctx, in, w := cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout()
			return service.AsOwner(dir, func() error {
				switch {
				case adopts:
					return adopt(ctx, in, w, yes, dir)
				case converts:
					return convert(in, w, yes, dir)
				}
				return repair(ctx, in, w, yes, dir)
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

// errBothWays refuses a repair with both --adopt and --convert.
var errBothWays = errors.Wrap(
	validate.ErrValidation,
	"give --adopt or --convert, not both: --adopt keeps the files of the new storage "+
		"layout, and --convert moves them aside",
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

// repair repairs the damage of the telemetry files of the data directory dir. It
// writes the report to w, then repairs when yes is true, or when the answer that it
// reads from in is yes.
func repair(
	ctx context.Context,
	in io.Reader,
	w io.Writer,
	yes bool,
	dir string,
) error {
	var (
		listed, agreed bool
		asked          error
	)
	rep, err := storage.Repair(ctx, func(rep cesium.Report) bool {
		listed = true
		if asked = list(w, rep); asked != nil {
			return false
		}
		agreed, asked = confirm(in, w, yes, "Repair the data?")
		return agreed
	}, layerConfig(dir))
	if err = errors.Join(err, asked); err != nil {
		return err
	}
	done := "Nothing to repair: the database opens."
	switch {
	case rep.Repaired:
		done = "\nRepaired. The Core can start."
	case listed:
		done = "\nChanged nothing."
	}
	_, err = fmt.Fprintln(w, done)
	return err
}

// goneNote says how to keep the data that leaves with the files that are gone.
const goneNote = `
To keep this data, do not repair yet. Put the files back in the cesium directory of the
data directory, then run synnax repair again. A repair goes on without this data.`

// keepNote says how to keep the data that a repair leaves out.
const keepNote = `
The next start of the Core can delete this data. To keep it, copy these files from the
cesium directory of the data directory before you repair.`

// list writes rep to w as tables, one for each list that holds an item. The files that
// are gone come first, since a person can put them back and repair again.
func list(w io.Writer, rep cesium.Report) error {
	var t tables
	t.addGone(rep)
	t.add("Bad frames in the storage log", "LOG\tOFFSET\tENTRIES", len(rep.BadFrames),
		func(i int) []any {
			b := rep.BadFrames[i]
			return []any{
				b.Generation,
				b.Offset,
				entries(b.FirstSequence, b.LastSequence),
			}
		})
	t.add("Parts of the checkpoint that do not read", "PART\tTIME RANGE\tREASON",
		len(rep.BadParts), func(i int) []any {
			b := rep.BadParts[i]
			return []any{b.ID, timeRange(b.TimeRange), b.Reason}
		})
	t.add("Channels that can lack samples of a bad part",
		"CHANNEL\tPART\tSEGMENTS\tTIME RANGE", len(rep.Unread), func(i int) []any {
			u := rep.Unread[i]
			var segments any = u.Segments
			if u.Segments == 0 {
				segments = "unknown"
			}
			return []any{u.Key, u.Part, segments, timeRange(u.TimeRange)}
		})
	t.add("Heads, logs, and parts that do not load", "FILE\tREASON",
		len(rep.BadFiles), func(i int) []any {
			return []any{rep.BadFiles[i].File, rep.BadFiles[i].Reason}
		})
	t.add("Channels whose deleted samples can be back",
		"CHANNEL\tSEGMENTS\tTIME RANGE", len(rep.Revived), func(i int) []any {
			r := rep.Revived[i]
			return []any{r.Key, r.Segments, timeRange(r.TimeRange)}
		})
	t.add("Data to rebuild", "CHANNEL\tSEGMENT\tSAMPLES\tBYTES\tTIME RANGE",
		len(rep.Rebuilt), func(i int) []any {
			r := rep.Rebuilt[i]
			return []any{r.Key, r.Segment, r.Samples, int64(r.Bytes), r.TimeRange}
		})
	t.add("Channels with samples whose unit is lost", "CHANNEL", len(rep.LostUnits),
		func(i int) []any { return []any{rep.LostUnits[i]} })
	t.addLeft(rep)
	t.add("Files to set aside", "CHANNEL\tFILE\tBYTES\tREASON",
		len(rep.Unrecovered), func(i int) []any {
			f := rep.Unrecovered[i]
			return []any{f.Key, f.Filename(), int64(f.Bytes), f.Reason}
		})
	t.add("Old files left in place without a segment", "FILE", len(rep.Unnamed),
		func(i int) []any { return []any{rep.Unnamed[i]} })
	t.add("Sealed segments with no data", "CHANNEL\tSEGMENT", len(rep.Buried),
		func(i int) []any { return []any{rep.Buried[i].Key, rep.Buried[i].Segment} })
	t.add("Records of the bad frames", recordHead, len(rep.Lost), record(rep.Lost))
	t.add("Records that break a rule", recordHead, len(rep.Skipped),
		record(rep.Skipped))
	return t.write(w)
}

// tables holds the cells of each line of a set of tables.
type tables [][]string

// addGone adds the files of rep that are gone, the data that loses its stamps with
// them, and how to keep that data.
func (t *tables) addGone(rep cesium.Report) {
	t.add("Segments whose files are gone", "CHANNEL\tFILE\tTIME RANGE",
		len(rep.Removed), func(i int) []any {
			s := rep.Removed[i]
			return []any{s.Key, s.Filename(), timeRange(s.TimeRange)}
		})
	t.add("Data that loses its stamps", "CHANNEL\tFILE\tSAMPLES\tBYTES\tTIME RANGE",
		len(rep.Untimed), func(i int) []any {
			r := rep.Untimed[i]
			return []any{
				r.Key,
				r.Filename(),
				r.Samples,
				int64(r.Bytes),
				timeRange(r.TimeRange),
			}
		})
	if len(rep.Removed) > 0 {
		*t = append(*t, []string{goneNote})
	}
}

// addLeft adds the data of rep that the repair leaves out, and how to keep it.
func (t *tables) addLeft(rep cesium.Report) {
	t.add("Data that the repair cannot place",
		"CHANNEL\tFILE\tSAMPLES\tBYTES\tTIME RANGE\tREASON", len(rep.Unplaced),
		func(i int) []any {
			r := rep.Unplaced[i]
			return []any{
				r.Key,
				r.Filename(),
				r.Samples,
				int64(r.Bytes),
				timeRange(r.TimeRange),
				r.Reason,
			}
		})
	t.add("Data with no check", "CHANNEL\tFILE\tBYTES\tREASON", len(rep.Tails),
		func(i int) []any {
			r := rep.Tails[i]
			return []any{r.Key, r.Filename(), int64(r.Bytes), r.Reason}
		})
	if len(rep.Unplaced)+len(rep.Tails) > 0 {
		*t = append(*t, []string{keepNote})
	}
}

// add adds a table with title and head, and the cells of line for each of n items. It
// adds nothing when n is zero.
func (t *tables) add(title, head string, n int, line func(i int) []any) {
	if n == 0 {
		return
	}
	*t = append(*t, []string{"\n" + title}, []string{head})
	for i := range n {
		fields := line(i)
		cells := make([]string, len(fields))
		for j, f := range fields {
			cells[j] = fmt.Sprint(f)
		}
		*t = append(*t, cells)
	}
}

// write writes t to w with aligned columns.
func (t *tables) write(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, cells := range *t {
		if _, err := fmt.Fprintln(tw, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

const recordHead = "ENTRY\tKIND\tCHANNEL\tTIME RANGE\tREASON"

// record returns the cells of each of records, under recordHead.
func record(records []cesium.RepairRecord) func(i int) []any {
	return func(i int) []any {
		r := records[i]
		return []any{r.Sequence, r.Kind, r.Key, timeRange(r.TimeRange), r.Reason}
	}
}

// entries names the entries from first to last.
func entries(first, last uint64) string {
	if first == last {
		return strconv.FormatUint(first, 10)
	}
	return fmt.Sprintf("%d to %d", first, last)
}

// timeRange names tr, or is empty for the zero range.
func timeRange(tr telem.TimeRange) string {
	if tr == telem.TimeRangeZero {
		return ""
	}
	return fmt.Sprint(tr)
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
