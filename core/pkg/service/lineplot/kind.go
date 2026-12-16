// Copyright 2026 Synnax Labs, Inc.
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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// KindOf returns the x-axis kind for an x channel of data type dt, with absent as no
// channel. A timestamp channel or no channel plots against time and keeps the time
// mode of prev, or absolute when prev is not time. Any other channel plots against its
// values.
func KindOf(dt *telem.DataType, prev XAxisKind) XAxisKind {
	if dt != nil && *dt != telem.TimestampT {
		return XAxisKind{Variant: ValueXAxisKind{}}
	}
	if t, ok := prev.Variant.(TimeXAxisKind); ok {
		return XAxisKind{Variant: t}
	}
	return absoluteTime()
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
// does not match the data type of its x1 channel, or when that channel does not exist.
func (w Writer) checkKind(ctx context.Context, lp LinePlot) error {
	dt, err := w.xDataType(ctx, lp)
	if errors.Is(err, query.ErrNotFound) {
		return validate.PathedError(
			errors.Wrapf(
				validate.ErrValidation,
				"channel %d does not exist",
				*lp.Channels.X1,
			),
			"channels.x1",
		)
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

// syncKind returns the action that makes the x1 kind of lp match the data type of its
// x1 channel, or false when it already matches. A missing x1 channel becomes no
// channel.
func (w Writer) syncKind(ctx context.Context, lp LinePlot) (Action, bool, error) {
	ch := lp.Channels.X1
	dt, err := w.xDataType(ctx, lp)
	if errors.Is(err, query.ErrNotFound) {
		ch, dt, err = nil, nil, nil
	}
	if err != nil {
		return Action{}, false, err
	}
	kind := KindOf(dt, lp.Axes.X1.Kind)
	if ch == lp.Channels.X1 && kind.Type() == lp.Axes.X1.Kind.Type() {
		return Action{}, false, nil
	}
	return NewSetXChannelAction(SetXChannelPayload{Channel: ch, Kind: kind}), true, nil
}

// withSyncedKind returns lp with the x1 kind that matches the data type of its x1
// channel. A missing x1 channel becomes no channel.
func (w Writer) withSyncedKind(ctx context.Context, lp LinePlot) (LinePlot, error) {
	a, changed, err := w.syncKind(ctx, lp)
	if err != nil || !changed {
		return lp, err
	}
	return Reduce(lp, a)
}

// SyncKinds sets the x1 kind of each line plot whose x1 channel is among keys, or of
// every line plot when keys is empty, to match the data type of the channel. A missing
// x1 channel becomes no channel.
func (w Writer) SyncKinds(ctx context.Context, keys ...channel.Key) error {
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
		a, changed, err := w.syncKind(ctx, *p)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		if _, err = w.Apply(ctx, p.Key, a); err != nil {
			return err
		}
	}
	return nil
}
