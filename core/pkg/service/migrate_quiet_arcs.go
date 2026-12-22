// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// newQuietArcMigration returns the migration that turns off the auto start of each Arc
// that waits only for channels of kept, the old time channels by the channel that each
// one timed. A v0.62 Core sent the times only while something read the timed channel,
// so such an Arc may never have acted, and now it acts on every sample. An Arc keeps
// its auto start when a task that starts by itself reads the timed channel, or a
// calculation of it. The migration runs after calculation.Service.ClockMigration, which
// fills kept.
func (l *Layer) newQuietArcMigration(kept calculation.KeptTimes) gorp.Migration {
	return migrate.New(
		"v63_hold_quiet_arcs",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			if len(kept) == 0 {
				return nil
			}
			tasks, err := l.startingTasks(ctx, tx)
			if err != nil {
				return err
			}
			waiting, sent, err := l.waitingArcs(ctx, tx, tasks, kept)
			if err != nil || len(waiting) == 0 {
				return err
			}
			for _, w := range waiting {
				read, err := l.reads(ctx, tx, tasks, w.timed, sent, kept)
				if err != nil {
					return err
				}
				if read {
					continue
				}
				if err = l.holdArc(ctx, tx, w); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// waitingArc is an Arc that waits only for old time channels.
type waitingArc struct {
	// tasks are the tasks that start the Arc.
	tasks []task.Task
	// times holds the time channels, and timed the channels that they timed.
	times, timed channel.Keys
}

// startingTasks returns the tasks that start when their Driver starts, by key.
func (l *Layer) startingTasks(
	ctx context.Context,
	tx gorp.Tx,
) (map[task.Key]task.Task, error) {
	var tasks []task.Task
	if err := l.Task.NewRetrieve().Entries(&tasks).Exec(ctx, tx); err != nil {
		return nil, err
	}
	tasks = lo.Filter(tasks, func(t task.Task, _ int) bool {
		starts, _ := t.Config["auto_start"].(bool)
		return starts
	})
	return lo.KeyBy(tasks, func(t task.Task) task.Key { return t.Key }), nil
}

// waitingArcs returns each Arc that one of tasks starts and that waits only for
// channels of kept, and the channels that the Arcs that tasks start read, directly or
// through a calculation.
func (l *Layer) waitingArcs(
	ctx context.Context,
	tx gorp.Tx,
	tasks map[task.Key]task.Task,
	kept calculation.KeptTimes,
) ([]waitingArc, set.Set[channel.Key], error) {
	arcs, err := storedArcs(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	var (
		times   = set.New(slices.Collect(maps.Keys(kept))...)
		waiting []waitingArc
		read    channel.Keys
	)
	for _, a := range arcs {
		starters, err := l.Arc.Tasks(ctx, tx, a.Base().Key)
		if err != nil {
			return nil, nil, err
		}
		starters = lo.Filter(starters, func(t task.Task, _ int) bool {
			_, starts := tasks[t.Key]
			return starts
		})
		if len(starters) == 0 {
			continue
		}
		reads, waits, err := l.Arc.WaitsFor(ctx, tx, a.Base().Key, times)
		if err != nil {
			return nil, nil, err
		}
		read = append(read, reads...)
		if waits {
			w := waitingArc{tasks: starters}
			for _, k := range reads {
				if timed, ok := kept[k]; ok {
					w.times, w.timed = append(w.times, k), append(w.timed, timed)
				}
			}
			waiting = append(waiting, w)
		}
	}
	sent, err := l.sentBy(ctx, tx, read, kept)
	return waiting, sent, err
}

// sentBy returns the channels that a read of keys made a v0.62 Core send: keys, and the
// channels that their calculations read. A time channel of kept made it send nothing
// else.
func (l *Layer) sentBy(
	ctx context.Context,
	tx gorp.Tx,
	keys channel.Keys,
	kept calculation.KeptTimes,
) (set.Set[channel.Key], error) {
	stops := slices.Collect(maps.Keys(kept))
	inputs, err := l.Calculation.Inputs(ctx, tx, keys, stops...)
	return set.New(append(inputs, keys...)...), err
}

// reads reports whether one of timed is in sent, the channels that the Arcs read, or is
// read by another of tasks, directly or through a calculation.
func (l *Layer) reads(
	ctx context.Context,
	tx gorp.Tx,
	tasks map[task.Key]task.Task,
	timed channel.Keys,
	sent set.Set[channel.Key],
	kept calculation.KeptTimes,
) (bool, error) {
	if slices.ContainsFunc(timed, sent.Contains) {
		return true, nil
	}
	var calcs []calculation.Calculation
	if err := l.Calculation.NewRetrieve().Entries(&calcs).Exec(ctx, tx); err != nil {
		return false, err
	}
	readers := slices.Clone(timed)
	for _, c := range calcs {
		if _, isTime := kept[c.Output]; isTime {
			continue
		}
		inputs, err := l.sentBy(ctx, tx, channel.Keys{c.Output}, kept)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(timed, inputs.Contains) {
			readers = append(readers, c.Output)
		}
	}
	readers = readers.Unique()
	_, effects, err := l.Channel.PlanDelete(ctx, tx, readers)
	if err != nil {
		return false, err
	}
	targets := set.New(lo.Map(readers, func(k channel.Key, _ int) gorp.Target {
		return gorp.NewTarget(string(resource.TypeChannel), k)
	})...)
	return slices.ContainsFunc(slices.Concat(
		effects.Restricts,
		effects.Weak,
		effects.Detaches,
		effects.Cascades,
	), func(e gorp.DeleteEffect) bool {
		id, ok := l.TaskHolders.TaskOf(e.Holder)
		if !ok || !targets.Contains(e.Target) {
			return false
		}
		key, err := uuid.Parse(id.Key)
		t, starts := tasks[key]
		// The Arcs are in sent already, by what their programs read.
		return err == nil && starts && t.Type != arctask.Type
	}), nil
}

// holdArc turns off the auto start of the tasks of w and tells a person why.
func (l *Layer) holdArc(ctx context.Context, tx gorp.Tx, w waitingArc) error {
	names := func(keys channel.Keys) (string, error) {
		var chs []channel.Channel
		if err := l.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&chs).
			Exec(ctx, tx); err != nil {
			return "", err
		}
		out := lo.Map(chs, func(c channel.Channel, _ int) string {
			return "`" + c.Name + "`"
		})
		slices.Sort(out)
		return strings.Join(slices.Compact(out), " and "), nil
	}
	times, err := names(w.times)
	if err != nil {
		return err
	}
	timed, err := names(w.timed)
	if err != nil {
		return err
	}
	sent := "that channel"
	if len(w.times) > 1 {
		sent = "those channels"
	}
	for _, t := range w.tasks {
		if _, err = l.Task.NewWriter(tx).Apply(ctx, t.Key, task.NewSetAction(
			task.SetPayload{Path: []string{"config", "auto_start"}, Value: false},
		)); err != nil {
			return err
		}
		if err = l.Status.NewWriter(tx).Set(ctx, &task.Status{
			Owner:   new(t.ResourceID()),
			Name:    t.Name,
			Variant: status.VariantWarning,
			Message: "Not started after the upgrade",
			Description: fmt.Sprintf(
				"This Arc waits only for %s. The earlier version sent %s only while "+
					"something read %s, so the Arc may not have acted. It now acts on "+
					"every sample. Check it, start it, and turn on auto start again.",
				times,
				sent,
				timed,
			),
			Time:    telem.Now(),
			Details: task.StatusDetails{Rack: t.Rack},
		}); err != nil {
			return err
		}
	}
	return nil
}
