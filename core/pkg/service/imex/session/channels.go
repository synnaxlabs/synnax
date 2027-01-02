// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// expressionField is the field of a calculation that names the channels it reads.
const expressionField = "expression"

// recorded reports whether storage holds samples of the channel id.
func (w *unitApply) recorded(id resource.ID) (bool, error) {
	key, err := channel.ParseKey(id.Key)
	if err != nil {
		return false, err
	}
	times, err := w.cfg.Channel.TimesWithData(w.ctx, key, telem.TimeRangeMax)
	return len(times) > 0, err
}

// placeChannels gives each stored channel that a line renames the handle and the folder
// of its file. Each text that names one by its old path follows.
func (w *unitApply) placeChannels() error {
	var (
		places = make(map[channel.Key]tree.Placement)
		files  = make(map[channel.Key]*unitRecord)
		wrong  []error
	)
	for _, l := range w.lines {
		if l.Type != resource.TypeChannel || l.Change != impact.UnitChangeRename ||
			!l.applies() {
			continue
		}
		key, err := channel.ParseKey(l.Record.Key)
		if err != nil {
			return err
		}
		opts, err := w.options(l.target.fileRecord, l.Record)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return l.target.at(err)
		}
		if err != nil {
			wrong = append(wrong, l.target.at(err))
			continue
		}
		places[key] = tree.Placement{
			Group: opts.Group, Handle: l.target.env.Name,
		}
		files[key] = l.target
	}
	if len(places) == 0 || len(wrong) > 0 {
		return errors.Join(wrong...)
	}
	refused, err := w.services.ChannelTree.Place(w.ctx, w.tx, places)
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(refused)) {
		wrong = append(wrong, files[key].at(channel.InFile(refused[key])))
	}
	return errors.Join(wrong...)
}

// calculationWrite is the write of the calculation of rec to the stored one, or to a
// new one when stored is nil.
type calculationWrite struct {
	rec    fileRecord
	stored *resource.ID
}

// writeCalculations deletes each calculation that a written channel has no more, and
// writes that of each other one. It also writes each calculation of m that reads a
// written channel, since a new type of the channel can change what it gives, and the
// write checks that against its file.
func (w *unitApply) writeCalculations(m *matcher) error {
	var (
		gone   []calculation.Key
		wrote  []channel.Key
		writes []calculationWrite
		add    = func(c *match) {
			write := calculationWrite{rec: *c.target.part}
			if c.core != nil && c.core.part != nil {
				write.stored = &c.core.partID
			}
			writes = append(writes, write)
		}
	)
	for _, l := range w.lines {
		if l.Type != resource.TypeChannel || l.target == nil || !l.applies() {
			continue
		}
		key, err := channel.ParseKey(l.id.Key)
		if err != nil {
			return err
		}
		wrote = append(wrote, key)
		if l.target.part != nil {
			add(l.match)
			continue
		}
		if l.core == nil || l.core.part == nil {
			continue
		}
		calc, err := resource.ParseUUIDKey(l.core.partID)
		if err != nil {
			return err
		}
		gone = append(gone, calc)
	}
	if len(wrote) == 0 {
		return nil
	}
	if err := w.cfg.Calculation.NewWriter(w.tx).Delete(w.ctx, gone...); err != nil {
		return err
	}
	readers, err := w.readersOf(m, wrote)
	if err != nil {
		return err
	}
	for _, c := range readers {
		add(c)
	}
	return w.writeInOrder(writes)
}

// readersOf returns the matches of m whose calculations stay the same and read one of
// the channels in wrote.
func (w *unitApply) readersOf(m *matcher, wrote []channel.Key) ([]*match, error) {
	// A write can change a channel at any time, so no lookup of a sample is needed.
	changed := lo.SliceToMap(
		wrote,
		func(key channel.Key) (channel.Key, telem.TimeRange) {
			return key, telem.TimeRangeMax
		},
	)
	dependents, err := w.cfg.Calculation.Dependents(w.ctx, w.tx, changed, nil)
	if err != nil {
		return nil, err
	}
	var readers []*match
	for _, c := range m.matches {
		if c.target.part == nil || !c.target.same(c.core) {
			continue
		}
		key, err := channel.ParseKey(c.core.id.Key)
		if err != nil {
			return nil, err
		}
		if _, ok := dependents[key]; ok {
			readers = append(readers, c)
		}
	}
	return readers, nil
}

// checkReads returns a validation error for each calculation in the files that reads a
// channel that a line deletes.
func (w *unitApply) checkReads(m *matcher) error {
	var (
		gone  = make(map[channel.Key]string)
		wrote = make(map[*match]string)
	)
	for _, l := range w.lines {
		if l.Type != resource.TypeChannel || !l.applies() {
			continue
		}
		if l.target != nil {
			wrote[l.match] = l.id.Key
			continue
		}
		key, err := channel.ParseKey(l.Record.Key)
		if err != nil {
			return err
		}
		gone[key] = l.Path
	}
	if len(gone) == 0 {
		return nil
	}
	var readers []calculation.Calculation
	if err := w.cfg.Calculation.NewRetrieve().
		Where(calculation.MatchReads(slices.Collect(maps.Keys(gone))...)).
		Entries(&readers).
		Exec(w.ctx, w.tx); err != nil || len(readers) == 0 {
		return err
	}
	reads := lo.SliceToMap(readers, func(
		c calculation.Calculation,
	) (string, []channel.Key) {
		return channel.ResourceID(c.Output).Key, c.Reads
	})
	var wrong []error
	for _, c := range m.matches {
		if c.target.part == nil {
			continue
		}
		output, ok := wrote[c]
		if !ok && c.target.same(c.core) {
			output = c.core.id.Key
		}
		for _, key := range reads[output] {
			if at, ok := gone[key]; ok {
				wrong = append(
					wrong,
					c.target.part.at(validate.PathedError(errors.Wrapf(
						validate.ErrValidation,
						"reads the channel of %q, which the files no longer hold",
						at,
					), expressionField)),
				)
			}
		}
	}
	return errors.Join(wrong...)
}

// writeInOrder makes each of writes after those of the calculations that it reads.
func (w *unitApply) writeInOrder(writes []calculationWrite) error {
	order, err := w.calculationOrder(lo.Map(writes, func(
		c calculationWrite,
		_ int,
	) fileRecord {
		return c.rec
	}))
	if err != nil {
		return err
	}
	w.recs.forget(resource.TypeCalculation)
	var wrong []error
	for _, i := range order {
		c := writes[i]
		if _, err = w.write(c.rec, c.stored); err == nil {
			continue
		}
		if !errors.Is(err, validate.ErrValidation) {
			return c.rec.at(err)
		}
		wrong = append(wrong, c.rec.at(err))
	}
	w.recs.forget(resource.TypeCalculation)
	return errors.Join(wrong...)
}
