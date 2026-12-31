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
// when a calculation writes the channel in a unit that does not convert to the new one.
// A calculation that keep accepts does not change, and nil keep accepts none.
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
			if err = checkUnit(output, units); err != nil {
				return err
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

// checkUnit returns an error wrapping validate.ErrValidation when the results of a
// calculation that uses units do not convert to the unit of output, its channel. A
// calculation gives no other results until someone changes it.
func checkUnit(output channel.Channel, units []channel.UnitUse) error {
	key, _ := channel.UnitOf(output, units)
	gives, has := output.Units[key], output.UnitText()
	if gives == "" || has == "" || !unit.Differ(gives, has) {
		return nil
	}
	from, known := unit.Find(gives)
	to, ok := unit.Find(has)
	if known && ok {
		if _, ok = unit.NewConversion(from, to); ok {
			return nil
		}
	}
	return validate.PathedError(
		validate.Errorf(
			"the calculation of channel %q gives its results in %s, which does not "+
				"convert to %s. Change the calculation, or correct the unit",
			output.Name, gives, has,
		),
		"unit",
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

// LabelChanges returns the calculations that give other numbers when the units of ch
// have the texts that ch holds, in place of the ones in snap. Those are calculations
// that read ch, and the one that writes it. It only counts the ones that Denied refuses
// with allowed. It compiles each calculation, so snap must not be an open snapshot,
// which blocks every write.
func (s *Service) LabelChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	ch channel.Channel,
	allowed func(resource.ID) bool,
) (effects []channel.UnitEffect, hidden int, err error) {
	var calcs []Calculation
	if err := s.NewRetrieve().
		Where(Or(MatchReads(ch.Key()), MatchOutputs(ch.Key()))).
		Entries(&calcs).
		Exec(ctx, snap); err != nil {
		return nil, 0, err
	}
	for _, c := range calcs {
		output, err := s.output(ctx, snap, c)
		if err != nil {
			return nil, 0, err
		}
		change, err := s.labelChange(ctx, snap, output, c, ch)
		if err != nil {
			return nil, 0, err
		}
		if change == nil {
			continue
		}
		if _, refused := s.Denied(c, allowed); refused {
			hidden++
			continue
		}
		effects = append(effects, channel.UnitEffect{
			Record:  output.ResourceID(),
			Name:    output.Name,
			Changes: []channel.UnitChange{*change},
		})
	}
	return effects, hidden, nil
}

// labelChange returns what c, which writes output, does once the units of ch have the
// texts that ch holds, or nil when it does the same.
func (s *Service) labelChange(
	ctx context.Context,
	snap gorp.Snapshot,
	output channel.Channel,
	c Calculation,
	ch channel.Channel,
) (*channel.UnitChange, error) {
	clocks, err := s.Clocks(ctx, snap, c.Reads)
	if err != nil {
		return nil, err
	}
	cfg := compiler.Config{
		ChannelService: s.channels,
		Channel:        output,
		Calculation:    c,
		Clocks:         clocks,
	}
	before, err := compiler.CompileIn(ctx, snap, cfg)
	if err != nil {
		// A calculation that does not compile gives no numbers.
		if refusesCalculation(err) {
			return nil, nil
		}
		return nil, err
	}
	cfg.Relabeled = &ch
	if output.Key() == ch.Key() {
		cfg.Channel = ch
	}
	after, err := compiler.CompileIn(ctx, snap, cfg)
	if refusesCalculation(err) {
		return &channel.UnitChange{Message: firstMessage(err), Refused: true}, nil
	}
	if err != nil || after.SameCode(before) {
		return nil, err
	}
	return &channel.UnitChange{Message: valuesChange}, nil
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
