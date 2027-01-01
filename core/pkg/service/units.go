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
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// unitAdopter is the service of a record that holds numbers which a new unit of a
// channel would change.
type unitAdopter interface {
	// AdoptUnits changes each record that uses a channel of labels so that its numbers
	// stay the same under the new unit. It leaves the holders that keep accepts, and
	// nil keep accepts none.
	AdoptUnits(
		ctx context.Context,
		tx gorp.Tx,
		labels map[channel.Key]channel.UnitLabel,
		keep func(holder gorp.Target) bool,
	) error
	// KeepUnits gives each record that uses the channel with key, and that names no
	// unit for it, the one that move leaves, so its numbers mean what they did. It
	// leaves the holders that keep accepts, and nil keep accepts none.
	KeepUnits(
		ctx context.Context,
		tx gorp.Tx,
		key channel.Key,
		move channel.UnitMove,
		keep func(holder gorp.Target) bool,
	) error
}

// keepUnits runs KeepUnits of each of adopters.
func keepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitMove,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	for _, a := range adopters {
		if err := a.KeepUnits(ctx, tx, key, move, keep); err != nil {
			return err
		}
	}
	return nil
}

// adoptUnits runs AdoptUnits of each of adopters.
func adoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
	adopters ...unitAdopter,
) error {
	if len(labels) == 0 {
		return nil
	}
	for _, a := range adopters {
		if err := a.AdoptUnits(ctx, tx, labels, keep); err != nil {
			return err
		}
	}
	return nil
}

// UnitTasksError is the validation error of a new unit for a channel that a task sets
// to another unit, or that tasks use without stating a unit that the new one converts
// to.
type UnitTasksError struct {
	// Sources holds the tasks whose scale or input sets the unit of the channel.
	Sources []resource.ID
	// Running holds the running tasks that write the channel. Each stores its samples
	// in the old unit until it starts again.
	Running []resource.ID
	// Outputs holds the tasks that send the values of the channel out of Synnax.
	Outputs []resource.ID
}

// Error implements error.
func (e UnitTasksError) Error() string { return e.Describe(resource.ID.String) }

// Unwrap returns validate.ErrValidation.
func (e UnitTasksError) Unwrap() error { return validate.ErrValidation }

// Describe returns the message of e with the name that name gives each task.
func (e UnitTasksError) Describe(name func(resource.ID) string) string {
	list := func(ids []resource.ID) string {
		return strings.Join(lo.Map(ids, func(id resource.ID, _ int) string {
			return name(id)
		}), ", ")
	}
	var parts []string
	if len(e.Sources) > 0 {
		parts = append(parts, "Change the unit in the scale or the input of each task "+
			"that sets it, then deploy the task: "+list(e.Sources)+".")
	}
	if len(e.Running) > 0 {
		parts = append(parts, "Stop each running task that writes the channel, "+
			"change the unit, and start it again: "+list(e.Running)+".")
	}
	if len(e.Outputs) > 0 {
		parts = append(parts, "Remove the channel from each task that sends it out, "+
			"since the task cannot use the new unit: "+list(e.Outputs)+".")
	}
	return strings.Join(parts, " ")
}

// unitCheck refuses a new unit that a task would get wrong.
type unitCheck struct {
	channels *channel.Service
	// stated returns the unit that a task states for a channel, or an empty string.
	stated  func(context.Context, gorp.Snapshot, task.Key, channel.Key) (string, error)
	holders *taskconfig.Holders
	status  *status.Service
}

// check returns a UnitTasksError for an edit that makes c from prev in four cases:
//
//   - A task that writes c states another unit. A deploy goes on, since its task states
//     the unit too, and the last deploy decides.
//   - The new samples of c, which is stored, get another unit while a task that states
//     none runs and writes it. The task goes on when c has no unit any more, since that
//     converts no sample.
//   - c left a unit, which moved reports, and a task that sends its values out states no
//     unit that the new one converts to.
//   - c got a first unit or another label, and a task that sends its values out states a
//     unit that it does not convert to. The task would skip every later command.
//
// deploys is the task whose deploy gives c the unit that it states, or zero.
func (u unitCheck) check(
	ctx context.Context,
	tx gorp.Tx,
	prev, c channel.Channel,
	moved bool,
	deploys resource.ID,
) error {
	uses, err := u.channels.Uses(ctx, tx, []channel.Key{c.Key()})
	if err != nil {
		return err
	}
	var (
		writers []task.Key
		refused UnitTasksError
	)
	for _, use := range uses[0] {
		// An automation names the unit that it was written in, and a Sift stream
		// starts a new flow.
		if use.Holder.Table == arc.DriftTable ||
			use.Holder.Table == streamedChannels.Table {
			continue
		}
		id, ok := u.holders.TaskOf(use.Holder)
		reads := use.Direction == channel.DirectionRead
		if !ok || id == deploys {
			continue
		}
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return err
		}
		stated, err := u.stated(ctx, tx, key, c.Key())
		if err != nil {
			return err
		}
		switch {
		case reads:
			takes := stated != "" && unit.Converts(c.UnitText(), stated)
			skips := stated != "" && c.UnitText() != ""
			if !takes && (moved || skips) {
				refused.Outputs = append(refused.Outputs, id)
			}
		case stated != "":
			if stated != c.UnitText() && deploys.IsZero() {
				refused.Sources = append(refused.Sources, id)
			}
		case !c.Virtual && c.Unit != prev.Unit && c.UnitText() != "":
			writers = append(writers, key)
		}
	}
	if len(writers) > 0 {
		running, err := task.Running(ctx, tx, u.status, writers)
		if err != nil {
			return err
		}
		refused.Running = lo.Map(running, func(k task.Key, _ int) resource.ID {
			return task.ResourceID(k)
		})
	}
	if len(refused.Sources)+len(refused.Running)+len(refused.Outputs) == 0 {
		return nil
	}
	return refused
}

// newArcListMigration returns the migration that stores the channels of each Arc.
// AdoptUnits finds an Arc by them, and a Driver can give a channel its first unit as
// soon as the Core opens. The migration runs after each one that changes a stored Arc.
func newArcListMigration(arcs *arc.Service) gorp.Migration {
	return migrate.New(
		"v63_list_arc_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return arcs.StoreLists(ctx, tx)
		},
	)
}

// newUnitMigration returns the migration that keeps the numbers of adopters as they
// were for each channel that got its unit before a typed unit converted the number.
func newUnitMigration(
	channels *channel.Service,
	adopters ...unitAdopter,
) gorp.Migration {
	return migrate.New(
		"v63_adopt_channel_units",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			units, err := channels.AllUnitTexts(ctx, tx)
			if err != nil {
				return err
			}
			return adoptUnits(ctx, tx, vis.FirstLabels(units), nil, adopters...)
		},
	)
}
