// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// AdoptUnits makes each calculation that uses a channel of labels which gets its first
// unit ignore that unit when the unit would change its results. The expression has
// numbers from before the unit, such as 50psi beside a channel in bar, and the first
// unit of an output says what its samples are already in. A calculation that ignores
// units also stops when a new label leaves its results the same without that. One that
// keep accepts does not change, and nil keep accepts none.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	first := channel.FirstUnits(labels)
	keys := slices.Collect(maps.Keys(labels))
	var calcs []Calculation
	if err := s.NewRetrieve().
		Where(Or(MatchReads(keys...), MatchOutputs(keys...))).
		Entries(&calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, c := range calcs {
		if keep != nil &&
			keep(gorp.NewTarget(string(resource.TypeCalculation), c.Key)) {
			continue
		}
		stored := c.Units
		c.Units = channel.IgnoreUnits(stored, channelsOf(c), first)
		if len(c.Units) == 0 {
			continue
		}
		output, err := s.output(ctx, tx, c)
		if err != nil {
			return err
		}
		units, err := w.settleUnits(ctx, output, c)
		if err != nil {
			return err
		}
		if slices.Equal(units, stored) {
			continue
		}
		if err := w.setUnits(ctx, c.Key, units); err != nil {
			return err
		}
	}
	return nil
}

// KeepUnits makes each calculation that uses the channel with key, and that names no
// unit for it, keep the unit that move leaves. So a calculation that reads the channel
// gives the same results, and one that writes it gives the same numbers in the old
// unit, which each reader converts. It returns an error wrapping validate.ErrValidation
// when a calculation writes the channel in a unit that does not convert to the new one,
// or writes whole numbers, which the new unit makes fractions. A calculation that keep
// accepts does not change, and nil keep accepts none.
func (s *Service) KeepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitMove,
	keep func(holder gorp.Target) bool,
) error {
	var calcs []Calculation
	if err := s.NewRetrieve().
		Where(Or(MatchReads(key), MatchOutputs(key))).
		Entries(&calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, c := range calcs {
		if keep != nil &&
			keep(gorp.NewTarget(string(resource.TypeCalculation), c.Key)) {
			continue
		}
		units := move.Uses(c.Units, key)
		if c.Output == key {
			output, err := s.output(ctx, tx, c)
			if err != nil {
				return err
			}
			if err = checkOutput(output, units); err != nil {
				return validate.PathedError(err, "unit")
			}
		}
		if slices.Equal(units, c.Units) {
			continue
		}
		if err := w.setUnits(ctx, c.Key, units); err != nil {
			return err
		}
	}
	return nil
}

// checkOutput returns an error wrapping validate.ErrValidation when output, a channel
// with a new unit, cannot hold the results of its calculation, which uses units.
func checkOutput(output channel.Channel, units []channel.UnitUse) error {
	return errors.Combine(checkUnit(output, units), checkWhole(output, units))
}

// outputRefusal returns the error of checkOutput as a change, or none for no error.
func outputRefusal(
	output channel.Channel,
	units []channel.UnitUse,
) []channel.UnitChange {
	err := checkOutput(output, units)
	if err == nil {
		return nil
	}
	return []channel.UnitChange{{Message: err.Error(), Refused: true}}
}

// checkUnit returns an error wrapping validate.ErrValidation when the results of a
// calculation that uses units do not convert to the unit of output, its channel. A
// calculation gives no other results until someone changes it.
func checkUnit(output channel.Channel, units []channel.UnitUse) error {
	key, _ := channel.UnitOf(output, units)
	gives, has := output.Units[key], output.UnitText()
	if gives == "" || has == "" || !unit.Differ(gives, has) ||
		unit.Converts(gives, has) {
		return nil
	}
	return validate.Errorf(
		"the calculation of channel %q gives its results in %s, which does not "+
			"convert to %s. Change the calculation, or correct the unit",
		output.Name, gives, has,
	)
}

// checkWhole returns an error wrapping validate.ErrValidation when a calculation that
// uses units gives whole numbers in another unit than output, its channel, has. Its
// results would then be float64, which output does not hold.
func checkWhole(output channel.Channel, units []channel.UnitUse) error {
	if channel.TypeOf(output, units) == output.DataType {
		return nil
	}
	key, _ := channel.UnitOf(output, units)
	return validate.Errorf(
		"the calculation of channel %q gives whole numbers in %s, and in %s they have "+
			"a fraction. Make the expression give an f64, or correct the unit",
		output.Name, output.Units[key], output.UnitText(),
	)
}

// channelsOf returns the channels that c reads and the one that it writes.
func channelsOf(c Calculation) []channel.Key {
	return append(slices.Clone(c.Reads), c.Output)
}

// setUnits stores units as the units of the calculation with key, and broadcasts a set
// of them.
func (w Writer) setUnits(ctx context.Context, key Key, units []channel.UnitUse) error {
	var next Calculation
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Calculation](key)).
		Change(func(_ gorp.Context, stored *Calculation) *Calculation {
			stored.Units = units
			next = *stored
			return stored
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.attach(next, NewSetAction(SetPayload{Path: []string{"units"}, Value: units}))
	return nil
}

// valuesChange is the message of a calculation that gives other numbers.
const valuesChange = "the calculation gives other numbers"

// ChannelChanges returns the calculations that give other numbers when a corrected unit
// gives the channel of next, in place of the one in snap, the units that next holds.
// Those are calculations that read the channel, and the one that writes it. With
// another unit for its new samples, it returns the calculations that cannot take the
// channel as they did, and the one for which KeepUnits refuses the change. The others
// convert those samples, or keep the unit that they had. It only counts the ones that
// Denied refuses with allowed. It compiles each calculation, so snap must not be an
// open snapshot, which blocks every write.
func (s *Service) ChannelChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	next channel.Channel,
	allowed func(resource.ID) bool,
) (effects []channel.UnitEffect, hidden int, err error) {
	var prev channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(next.Key())).
		Entry(&prev).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	move, moved := channel.UnitMoveOf(prev, next)
	corrects := prev.Unit == next.Unit
	return s.unitEffects(ctx, snap, next.Key(), allowed, func(
		c Calculation, output channel.Channel,
	) (changes []channel.UnitChange, err error) {
		reads := slices.Contains(c.Reads, next.Key())
		uses := move.Uses(c.Units, next.Key())
		if reads {
			changes = channel.SampleChanges(prev, next, c.Units, uses)
		}
		if c.Output == next.Key() {
			// KeepUnits refuses only a move.
			if !moved {
				writes := channel.WriteChanges(prev, next, c.Units, uses)
				changes = append(changes, writes...)
			} else if refused := outputRefusal(next, uses); len(refused) > 0 {
				return append(changes, refused...), nil
			}
		}
		retyped := channel.TypeOf(prev, c.Units) != channel.TypeOf(next, uses)
		if !corrects && (!reads || !retyped) {
			return changes, nil
		}
		same, refused, err := s.compare(ctx, snap, output, c, next, uses)
		if corrects && !same && len(refused) == 0 {
			refused = []channel.UnitChange{{Message: valuesChange}}
		}
		return append(changes, refused...), err
	})
}

// unitEffects returns the effect of each calculation that reads or writes the channel
// with key and that changesOf returns a change for, by the rules of ChannelChanges.
// changesOf gets the calculation and the channel that it writes.
func (s *Service) unitEffects(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	allowed func(resource.ID) bool,
	changesOf func(Calculation, channel.Channel) ([]channel.UnitChange, error),
) (effects []channel.UnitEffect, hidden int, err error) {
	var calcs []Calculation
	if err := s.NewRetrieve().
		Where(Or(MatchReads(key), MatchOutputs(key))).
		Entries(&calcs).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	for _, c := range calcs {
		output, err := s.output(ctx, snap, c)
		if err != nil {
			return nil, 0, err
		}
		changes, err := changesOf(c, output)
		if err != nil {
			return nil, 0, err
		}
		if len(changes) == 0 {
			continue
		}
		if _, refused := s.Denied(c, allowed); refused {
			hidden++
			continue
		}
		effects = append(effects, channel.UnitEffect{
			Record:  output.ResourceID(),
			Name:    output.Name,
			Changes: changes,
		})
	}
	return effects, hidden, nil
}

// compare returns whether c, which writes output, does the same once it has uses and
// the units of ch are the ones that ch holds, and why it does not compile then. A
// calculation that does not compile now gives no numbers, so it does the same.
func (s *Service) compare(
	ctx context.Context,
	snap gorp.Snapshot,
	output channel.Channel,
	c Calculation,
	ch channel.Channel,
	uses []channel.UnitUse,
) (same bool, refused []channel.UnitChange, err error) {
	clocks, err := s.Clocks(ctx, snap, c.Reads)
	if err != nil {
		return false, nil, err
	}
	cfg := compiler.Config{
		ChannelService: s.channels,
		Channel:        output,
		Calculation:    c,
		Clocks:         clocks,
	}
	before, err := compiler.CompileIn(ctx, snap, cfg)
	if refusesCalculation(err) {
		return true, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	cfg.Relabeled = &ch
	cfg.Calculation.Units = uses
	if output.Key() == ch.Key() {
		cfg.Channel = ch
	}
	after, err := compiler.CompileIn(ctx, snap, cfg)
	if refusesCalculation(err) {
		return false, []channel.UnitChange{
			{Message: firstMessage(err), Refused: true},
		}, nil
	}
	if err != nil {
		return false, nil, err
	}
	return after.SameCode(before), nil, nil
}

// firstMessage returns the message of the first error in the diagnostics of err, or the
// whole text of an err that holds none.
func firstMessage(err error) string {
	if found, ok := errors.AsType[*diagnostics.Diagnostics](err); ok {
		if failed := found.Errors(); len(failed) > 0 {
			return failed[0].Message
		}
	}
	return err.Error()
}
