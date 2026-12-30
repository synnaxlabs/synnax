// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package purge provides the command that removes data that has no channel.
package purge

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// NewCmd returns the command that lists or removes the data that no channel names.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "purge [channel...]",
		Short: "List or remove data that has no channel",
		Long: "Lists the channels that have data in storage but no channel record " +
			"and no delete in progress, with the bytes of their data. With channel " +
			"keys, the command removes the data of those channels. Stop the Core " +
			"first. Without --data, the command uses the data directory of the Core " +
			"service, if there is one.",
		Example: "synnax purge --data /mnt/ssd1\n" +
			"synnax purge 12 13 --data /mnt/ssd1",
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			keys, err := parseKeys(args)
			if err != nil {
				return err
			}
			start.DisablePermissionBits()
			dir, err := service.DataDir()
			if err != nil {
				return err
			}
			// An open writes files also when it only lists the data.
			return service.AsOwner(dir, func() error {
				return run(cmd.Context(), cmd.OutOrStdout(), dir, version.Get(), keys)
			})
		},
	}
	start.AddDataFlag(cmd)
	return cmd
}

func parseKeys(args []string) ([]channel.Key, error) {
	keys := make([]channel.Key, len(args))
	for i, arg := range args {
		k, err := strconv.ParseUint(arg, 10, 32)
		if err != nil {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"%q is not a channel key",
				arg,
			)
		}
		keys[i] = channel.Key(k)
	}
	return lo.Uniq(keys), nil
}

// run lists the data of dir that no channel names, or removes the data of keys, as a
// Core of version vsn. A failed removal of the data of a key of keys fails a purge, and
// every other fault that storage survives goes to w. run writes no log.
func run(
	ctx context.Context,
	w io.Writer,
	dir, vsn string,
	keys []channel.Key,
) error {
	var faults faultLog
	layer, err := storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:        dir,
		Version:        vsn,
		UpdateDisabled: new(true),
		// A purge does not know whether the Core runs with compression off.
		CompressionDisabled: new(true),
		ErrorHandler:        faults.add,
	})
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		return purge(ctx, w, layer, &faults, keys, runLayer(ctx, layer))
	}
	kept, err := channel.KeptData(ctx, layer.Gorp, layer.TS)
	if err = errors.Join(err, layer.Close(ctx)); err != nil {
		return errors.Join(report(w, faults.all()), err)
	}
	if err = list(w, kept); err != nil {
		return err
	}
	return report(w, faults.all())
}

// runLayer runs layer, as a delete waits for the run and the run removes the deleted
// files. The returned stop waits until the files of keys are gone or a removal that
// holds them fails, then stops the run and waits for it. stop returns no failed
// removal, which faults holds for each key.
func runLayer(
	ctx context.Context,
	layer *storage.Layer,
) (stop func(keys []channel.Key) error) {
	runCtx, cancel := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- layer.Run(runCtx) }()
	return func(keys []channel.Key) error {
		err := layer.TS.WaitRemoved(ctx, channel.Keys(keys).Uint32())
		cancel()
		return errors.Join(
			errors.Skip(err, cesium.ErrRemoveFailed),
			errors.Skip(<-ran, context.Canceled),
		)
	}
}

// report writes each fault that storage survived, such as a channel directory that the
// open skips, which no list or purge names.
func report(w io.Writer, faults []error) error {
	for _, fault := range faults {
		if _, err := fmt.Fprintf(w, "\nStorage reported: %s\n", fault); err != nil {
			return err
		}
	}
	return nil
}

// list writes kept as a table, or says that no channel holds such data.
func list(w io.Writer, kept []cesium.StoredKey) error {
	if len(kept) == 0 {
		_, err := fmt.Fprintln(w, "No channel holds data without a channel record.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "CHANNEL\tBYTES"); err != nil {
		return err
	}
	for _, k := range kept {
		if _, err := fmt.Fprintf(tw, "%d\t%d\n", k.Key, k.Size); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(
		w,
		"\nTo remove the data, run synnax purge <channel>. To keep it, restore the "+
			"channel records from a backup.",
	)
	return err
}

// faultLog collects the errors that the storage layer survives. It is safe for
// concurrent use, since removals report from their own routines.
type faultLog struct {
	mu   sync.Mutex
	errs []error
}

func (f *faultLog) add(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, err)
}

func (f *faultLog) all() []error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.errs)
}

// purge removes the data of keys from layer, closes layer, and writes the result and
// the reports of faults to w. A failed removal of the data of a key of keys fails it,
// and so does a failed removal of a clock that the purge ends with its last key.
func purge(
	ctx context.Context,
	w io.Writer,
	layer *storage.Layer,
	faults *faultLog,
	keys []channel.Key,
	stop func(keys []channel.Key) error,
) error {
	empty, ended, err := purgeKeys(ctx, layer, faults, keys)
	purged := set.New(slices.Concat(keys, ended)...)
	// stop waits for the removals, so a removal that fails reaches faults first.
	var stored []cesium.StoredKey
	if err = errors.Join(err, stop(purged.Slice())); err == nil {
		stored, err = layer.TS.Keys()
	}
	if err = errors.Join(err, layer.Close(ctx)); err != nil {
		return errors.Join(report(w, faults.all()), err)
	}
	removals, other := lo.FilterReject(faults.all(), func(err error, _ int) bool {
		return errors.Is(err, cesium.ErrRemoveFailed)
	})
	kept := set.New(
		lo.FilterMap(stored, func(k cesium.StoredKey, _ int) (channel.Key, bool) {
			return channel.Key(k.Key), purged.Contains(channel.Key(k.Key))
		})...,
	)
	// A purged key whose removal failed after its files went, such as at the sync of
	// the root, also fails the purge, so that a rerun makes the removal durable.
	failed := set.New(kept.Slice()...)
	for _, err := range removals {
		if chErr, ok := errors.AsType[cesium.ChannelError](err); ok &&
			purged.Contains(channel.Key(chErr.Key)) {
			failed.Add(channel.Key(chErr.Key))
		}
	}
	gone := lo.Reject(
		keys,
		func(k channel.Key, _ int) bool { return failed.Contains(k) },
	)
	// The purge does not know which of its keys ended a clock, so a clock whose
	// removal failed holds back the success line of every key.
	if lo.SomeBy(ended, failed.Contains) {
		gone = nil
	}
	var result strings.Builder
	if removed, _ := lo.Difference(gone, empty); len(removed) > 0 {
		result.WriteString("Removed the data of " + channels(removed) + ".\n")
	}
	if emptyGone := lo.Intersect(gone, empty); len(emptyGone) > 0 {
		result.WriteString(noData(emptyGone))
	}
	if _, err = io.WriteString(w, result.String()); err != nil {
		return err
	}
	if len(failed) == 0 {
		return report(w, faults.all())
	}
	if err = report(w, other); err != nil {
		return err
	}
	if len(kept) > 0 {
		removals = append([]error{stillOnDisk(kept)}, removals...)
	}
	return errors.Join(removals...)
}

// stillOnDisk returns the refusal of the purge of keys, whose files storage still
// holds. It matches cesium.ErrRemoveFailed. A removal failure of another key, such as
// a deleted data channel of an index, can keep the files.
func stillOnDisk(keys set.Set[channel.Key]) error {
	sorted := keys.Slice()
	slices.Sort(sorted)
	return errors.Mark(errors.Newf(
		"the data of %s is still on disk. Fix the cause of each failed removal, "+
			"then run this command again",
		channels(sorted),
	), cesium.ErrRemoveFailed)
}

// purgeKeys purges keys from layer as channel.Purge does, and also returns each clock
// other than keys that the purge removes with its last user. It removes nothing when
// storage sends faults the error of a part that it cannot read, as that part can name a
// user of a clock.
func purgeKeys(
	ctx context.Context,
	layer *storage.Layer,
	faults *faultLog,
	keys []channel.Key,
) (empty, ended channel.Keys, err error) {
	read := len(faults.all())
	before, err := layer.TS.Keys()
	if err != nil {
		return nil, nil, err
	}
	if slices.ContainsFunc(faults.all()[read:], func(err error) bool {
		return errors.Is(err, cesium.ErrPartReadFailed)
	}) {
		return nil, nil, errors.Wrap(
			cesium.ErrPartReadFailed,
			"failed to read the users of each clock, so the purge removes nothing",
		)
	}
	if empty, err = channel.Purge(ctx, layer.Gorp, layer.TS, keys); err != nil {
		return nil, nil, err
	}
	after, err := layer.TS.Keys()
	if err != nil {
		return nil, nil, err
	}
	held := set.New(lo.FilterMap(after, func(k cesium.StoredKey, _ int) (
		channel.Key,
		bool,
	) {
		return channel.Key(k.Key), !k.Deleted
	})...)
	named := set.New(keys...)
	// An index with a channel record keeps its files after the purge removes its last
	// user, so a clock ended only when storage no longer holds it.
	ended = lo.FilterMap(before, func(k cesium.StoredKey, _ int) (channel.Key, bool) {
		key := channel.Key(k.Key)
		return key, len(k.Users) > 0 && !held.Contains(key) && !named.Contains(key)
	})
	return empty, ended, nil
}

// channels names keys as prose: "channel 12", "channels 12 and 13", or "channels 12,
// 13, and 14".
func channels(keys []channel.Key) string {
	names := lo.Map(keys, func(k channel.Key, _ int) string {
		return strconv.FormatUint(uint64(k), 10)
	})
	switch len(names) {
	case 1:
		return "channel " + names[0]
	case 2:
		return "channels " + names[0] + " and " + names[1]
	}
	return "channels " + strings.Join(names[:len(names)-1], ", ") + ", and " +
		names[len(names)-1]
}

// noData returns the line that names keys as holding no data.
func noData(keys []channel.Key) string {
	names := channels(keys)
	verb := lo.Ternary(len(keys) == 1, "holds", "hold")
	return strings.ToUpper(names[:1]) + names[1:] + " " + verb + " no data.\n"
}
