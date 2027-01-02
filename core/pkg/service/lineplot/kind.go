// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"context"
	"reflect"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// kindOf returns the x-axis kind for an x channel of data type dt, with absent as no
// channel. A timestamp channel or no channel plots against time and keeps the time
// mode of prev, or absolute when prev is not time. Any other channel plots against its
// values.
func kindOf(dt *telem.DataType, prev XAxisKind) XAxisKind {
	if dt != nil && *dt != telem.TimestampT {
		return XAxisKind{Variant: ValueXAxisKind{}}
	}
	if t, ok := prev.Variant.(TimeXAxisKind); ok {
		return XAxisKind{Variant: t}
	}
	return absoluteTime()
}

// resetX gives x another kind or channel and returns its bounds to auto, as they mean
// nothing for the new one. An axis that plots time has no unit.
func resetX(x *XAxis, kind XAxisKind) {
	x.Kind = kind
	x.Bounds = nil
	x.ManualBounds = ManualBounds{}
	if _, ok := kind.Variant.(TimeXAxisKind); ok {
		x.Units = ""
	}
}

// xDataType returns the data type of the x1 channel of lp, or nil when lp has no x1
// channel. It returns an error wrapping query.ErrNotFound when the channel does not
// exist.
func (w Writer) xDataType(ctx context.Context, lp LinePlot) (*telem.DataType, error) {
	if lp.Channels.X1 == nil {
		return nil, nil
	}
	var ch channel.Channel
	if err := w.channel.NewRetrieve().
		Where(channel.MatchKeys(*lp.Channels.X1)).
		Entry(&ch).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	return &ch.DataType, nil
}

// checkKind returns an error wrapping validate.ErrValidation when the x1 kind of lp
// does not match the data type of its x1 channel. A deleted x1 channel has no data
// type, so any kind matches it.
func (w Writer) checkKind(ctx context.Context, lp LinePlot) error {
	dt, err := w.xDataType(ctx, lp)
	if errors.Is(err, query.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, isTime := lp.Axes.X1.Kind.Variant.(TimeXAxisKind)
	if wantTime := dt == nil || *dt == telem.TimestampT; isTime != wantTime {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"kind %s does not match the data type of the x channel",
			lp.Axes.X1.Kind.Type(),
		), "axes.x1.kind")
	}
	return nil
}

// xChanged reports whether next has another x1 channel or kind than prev.
func xChanged(prev, next LinePlot) bool {
	return !reflect.DeepEqual(prev.Channels.X1, next.Channels.X1) ||
		!reflect.DeepEqual(prev.Axes.X1.Kind, next.Axes.X1.Kind)
}

// synced returns lp with the x1 kind that matches the data type of its x1 channel, and
// whether that changed lp. A plot with a deleted x1 channel keeps its kind. A kind
// change resets the x1 bounds to auto when resetBounds is true.
func (w Writer) synced(
	ctx context.Context,
	lp LinePlot,
	resetBounds bool,
) (LinePlot, bool, error) {
	dt, err := w.xDataType(ctx, lp)
	if errors.Is(err, query.ErrNotFound) {
		return lp, false, nil
	}
	if err != nil {
		return lp, false, err
	}
	x := &lp.Axes.X1
	kind := kindOf(dt, x.Kind)
	if reflect.DeepEqual(kind, x.Kind) {
		return lp, false, nil
	}
	prev := *x
	resetX(x, kind)
	if !resetBounds {
		x.Bounds, x.ManualBounds = prev.Bounds, prev.ManualBounds
	}
	return lp, true, nil
}

// SyncKinds sets the x1 kind of each line plot whose x1 channel is among keys to match
// the data type of the channel, and resets the x1 bounds of each plot whose kind
// changes. A plot with a deleted x1 channel keeps its kind. SyncKinds runs none of the
// other checks of a write, so a plot that an older rule allowed still syncs.
func (w Writer) SyncKinds(ctx context.Context, keys ...channel.Key) error {
	return w.syncKinds(ctx, keys, func(channel.Key) bool { return true })
}

// SyncAllKinds sets the x1 kind of every line plot to match the data type of its x1
// channel, as SyncKinds does. It resets the x1 bounds of a plot whose kind changes only
// when its x1 channel is among changed, the channels whose data types changed while no
// line plot service ran. Any other plot keeps its bounds, as they hold for its channel.
func (w Writer) SyncAllKinds(ctx context.Context, changed ...channel.Key) error {
	return w.syncKinds(ctx, nil, func(key channel.Key) bool {
		return slices.Contains(changed, key)
	})
}

// syncKinds syncs the x1 kind of each line plot whose x1 channel is among keys, or of
// every line plot when keys is empty. It resets the x1 bounds of a plot whose kind
// changes when resetBounds holds for its x1 channel.
func (w Writer) syncKinds(
	ctx context.Context,
	keys []channel.Key,
	resetBounds func(channel.Key) bool,
) error {
	var plots []*LinePlot
	if err := w.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, p *LinePlot) (bool, error) {
			if len(keys) == 0 {
				return true, nil
			}
			return p.Channels.X1 != nil && slices.Contains(keys, *p.Channels.X1), nil
		})).
		Entries(&plots).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, p := range plots {
		reset := p.Channels.X1 != nil && resetBounds(*p.Channels.X1)
		next, changed, err := w.synced(ctx, *p, reset)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		if err = w.table.NewCreate().Entry(&next).Exec(ctx, w.tx); err != nil {
			return err
		}
		w.dispatcher.Attach(
			w.tx,
			next.Key,
			NewCreateAction(CreatePayload{LinePlot: next}),
		)
	}
	return nil
}
