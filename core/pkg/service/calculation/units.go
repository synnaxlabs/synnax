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
) []channel.ProgramChange {
	err := checkOutput(output, units)
	if err == nil {
		return nil
	}
	return []channel.ProgramChange{{Message: err.Error(), Refused: true}}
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

// Retype returns changes with the change of each calculated channel that then gets
// another data type, from a channel of changes or from another calculation. It compiles
// calculations, so snap must not be an open snapshot, which blocks every write.
func (s *Service) Retype(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
) (channel.Changes, error) {
	changes = slices.Clone(changes)
	for next := changes.Keys(); len(next) > 0; {
		var readers []Calculation
		if err := s.NewRetrieve().
			Where(MatchReads(next...)).
			Entries(&readers).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		next = nil
		for _, c := range readers {
			if !retypes(c, changes) {
				continue
			}
			output, err := s.output(ctx, snap, c)
			if err != nil {
				return nil, err
			}
			cfg, err := s.compilerConfig(ctx, snap, output, c)
			if err != nil {
				return nil, err
			}
			mod, err := compiler.CompileIn(ctx, snap, after(cfg, changes))
			if refusesCalculation(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			change, ok := changes.Of(c.Output)
			if !ok {
				change = channel.Change{Prev: output, Next: output}
			}
			if change.Next.DataType == mod.Channel.DataType {
				continue
			}
			change.Next.DataType = mod.Channel.DataType
			changes = slices.DeleteFunc(changes, func(ch channel.Change) bool {
				return ch.Next.Key() == c.Output
			})
			changes, next = append(changes, change), append(next, c.Output)
		}
	}
	return changes, nil
}

// retypes returns whether changes give c a channel that it reads in another data type.
func retypes(c Calculation, changes channel.Changes) bool {
	return slices.ContainsFunc(changes, func(ch channel.Change) bool {
		return slices.Contains(c.Reads, ch.Next.Key()) && ch.Retypes(c.Units)
	})
}

// AffectedBy returns the calculations that give other numbers after changes, which
// Retype returned. For a corrected unit, those are the calculations that read or write
// the channel and do something else with the new text. For another unit of the new
// samples, or another data type, it returns the calculations that cannot take the
// channel as they did, and the one for which KeepUnits refuses the change. The others
// convert those samples, or keep the unit that they had. It only counts the ones that
// Denied refuses with allowed. It compiles calculations, so snap must not be an open
// snapshot, which blocks every write.
func (s *Service) AffectedBy(
	ctx context.Context,
	snap gorp.Snapshot,
	changes channel.Changes,
	allowed func(resource.ID) bool,
) (effects []channel.AffectedProgram, hidden int, err error) {
	if len(changes) == 0 {
		return nil, 0, nil
	}
	var (
		calcs []Calculation
		keys  = changes.Keys()
	)
	if err := s.NewRetrieve().
		Where(Or(MatchReads(keys...), MatchOutputs(keys...))).
		Entries(&calcs).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	for _, c := range calcs {
		output, err := s.output(ctx, snap, c)
		if err != nil {
			return nil, 0, err
		}
		found, err := s.channelChanges(ctx, snap, output, c, changes)
		if err != nil {
			return nil, 0, err
		}
		if len(found) == 0 {
			continue
		}
		if _, refused := s.Denied(c, allowed); refused {
			hidden++
			continue
		}
		effects = append(effects, channel.AffectedProgram{
			Record: output.ResourceID(), Name: output.Name, Changes: found,
		})
	}
	return effects, hidden, nil
}

// channelChanges returns what changes in c, which writes output, after changes.
func (s *Service) channelChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	output channel.Channel,
	c Calculation,
	changes channel.Changes,
) (found []channel.ProgramChange, err error) {
	corrected := false
	for _, ch := range changes {
		key := ch.Next.Key()
		uses := ch.Move.Uses(c.Units, key)
		if slices.Contains(c.Reads, key) {
			found = append(
				found, channel.SampleChanges(ch.Prev, ch.Next, c.Units, uses)...,
			)
			corrected = corrected || ch.Corrects()
		}
		if c.Output != key {
			continue
		}
		corrected = corrected || ch.Corrects()
		// KeepUnits refuses only a move.
		if !ch.Moves() {
			found = append(
				found, channel.WriteChanges(ch.Prev, ch.Next, c.Units, uses)...,
			)
		} else if refused := outputRefusal(ch.Next, uses); len(refused) > 0 {
			return append(found, refused...), nil
		}
	}
	if !corrected && !retypes(c, changes) {
		return found, nil
	}
	same, refused, err := s.compare(ctx, snap, output, c, changes)
	if corrected && !same && len(refused) == 0 {
		refused = []channel.ProgramChange{{Message: valuesChange}}
	}
	return append(found, refused...), err
}

// compilerConfig returns the config that compiles c, which writes output.
func (s *Service) compilerConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	output channel.Channel,
	c Calculation,
) (compiler.Config, error) {
	clocks, err := s.Clocks(ctx, snap, c.Reads)
	return compiler.Config{
		ChannelService: s.channels,
		Channel:        output,
		Calculation:    c,
		Clocks:         clocks,
	}, err
}

// after returns cfg as it is after changes.
func after(cfg compiler.Config, changes channel.Changes) compiler.Config {
	cfg.Changes = changes
	cfg.Calculation.Units = changes.Uses(cfg.Calculation.Units)
	if change, ok := changes.Of(cfg.Channel.Key()); ok {
		cfg.Channel = change.Next
	}
	return cfg
}

// compare returns whether c, which writes output, does the same after changes, and why
// it does not compile then. A calculation that does not compile now gives no numbers,
// so
// it does the same.
func (s *Service) compare(
	ctx context.Context,
	snap gorp.Snapshot,
	output channel.Channel,
	c Calculation,
	changes channel.Changes,
) (same bool, refused []channel.ProgramChange, err error) {
	cfg, err := s.compilerConfig(ctx, snap, output, c)
	if err != nil {
		return false, nil, err
	}
	now, err := compiler.CompileIn(ctx, snap, cfg)
	if refusesCalculation(err) {
		return true, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	then, err := compiler.CompileIn(ctx, snap, after(cfg, changes))
	if refusesCalculation(err) {
		return false, []channel.ProgramChange{
			{Message: firstMessage(err), Refused: true},
		}, nil
	}
	if err != nil {
		return false, nil, err
	}
	return then.SameCode(now), nil, nil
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
