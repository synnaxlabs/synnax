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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// recorded reports whether storage holds samples of the channel id.
func (w *unitApply) recorded(id resource.ID) (bool, error) {
	key, err := channel.ParseKey(id.Key)
	if err != nil {
		return false, err
	}
	types, err := w.cfg.Channel.DataTypes(w.ctx, key, telem.TimeRangeMax)
	return len(types) > 0, err
}

// placeChannel gives the stored channel of l the name and the folder of its file. Each
// text that names the channel by its old path follows.
func (w *unitApply) placeChannel(l *unitLine) error {
	key, err := channel.ParseKey(l.Record.Key)
	if err != nil {
		return err
	}
	opts, err := w.options(l.target.fileRecord, l.Record)
	if err != nil {
		return err
	}
	_, err = w.services.ChannelTree.Dispatch(
		w.ctx,
		w.tx,
		"",
		key,
		nil,
		channel.NewRenameAction(channel.RenamePayload{Name: l.target.env.Name}),
		channel.NewSetAction(channel.SetPayload{
			Path: []string{"group"}, Value: opts.Group,
		}),
	)
	return channel.WithoutPosition(err)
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
	readers, err := w.cfg.Calculation.Dependents(w.ctx, w.tx, wrote...)
	if err != nil {
		return err
	}
	for _, c := range m.matches {
		if c.target.part == nil || !c.target.same(c.core) {
			continue
		}
		key, err := channel.ParseKey(c.core.id.Key)
		if err != nil {
			return err
		}
		if readers.Contains(key) {
			add(c)
		}
	}
	return w.writeInOrder(writes)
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
