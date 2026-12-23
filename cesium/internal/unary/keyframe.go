// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// SeekKeyframe moves the view to the last keyframe at or before ts, from which a Next
// reads frames that decode up to ts. It returns false when the bounds hold no such
// keyframe, or when a frame between it and ts is missing, and then leaves the view
// where SeekLE does when it finds no sample. A channel that is not video stops the
// iterator with an error that wraps validate.ErrValidation, and a failed read or lookup
// stops it with that error.
func (i *Iterator) SeekKeyframe(ctx context.Context, ts telem.TimeStamp) bool {
	ok := i.SeekLE(ctx, ts)
	if i.err != nil {
		return false
	}
	if i.Channel.DataType != telem.VideoT {
		i.err = channel.Wrap(i.Channel.Key, errors.Wrapf(validate.ErrValidation,
			"cannot seek a keyframe in a channel of type %s", i.Channel.DataType))
		return false
	}
	if !ok {
		return false
	}
	key, ok, err := i.lastKeyframe(ctx, ts)
	if !ok {
		i.internal.SeekGE(ctx, max(ts, i.bounds.Start))
		key = ts
	}
	i.seekView(key)
	i.seek, i.err = key, err
	return ok
}

// lastKeyframe returns the stamp of the last keyframe at or before ts, from the domain
// of the last sample there, and leaves the cursor at the domain of the keyframe.
func (i *Iterator) lastKeyframe(
	ctx context.Context,
	ts telem.TimeStamp,
) (telem.TimeStamp, bool, error) {
	tr := i.bounds.Start.Range(min(ts, i.bounds.End-1) + 1)
	_, end, err := i.samples(ctx, tr)
	if err != nil {
		return 0, false, err
	}
	for n := end - 1; ; n = i.internal.Samples() - 1 {
		if i.dataType() != telem.VideoT {
			return 0, false, nil
		}
		at, ok, err := i.keyframe(ctx, n)
		if err != nil {
			return 0, false, err
		}
		if ok {
			stamp, err := i.stampSample(ctx, at)
			if err != nil {
				return 0, false, err
			}
			return stamp, stamp >= i.bounds.Start, nil
		}
		// A frame decodes only when every frame since its keyframe does, so the domain
		// before must end at the frame before this one.
		clock, first := i.internal.Clock(), i.internal.Alignment()
		if !i.internal.Prev() || i.internal.Clock() != clock ||
			i.internal.Alignment().AddSamples(uint32(i.internal.Samples())) != first {
			return 0, false, i.internal.Error()
		}
	}
}

// keyframe returns the position of the last keyframe of the current domain at or before
// the sample at n, and false when it holds none.
func (i *Iterator) keyframe(
	ctx context.Context,
	n int64,
) (int64, bool, error) {
	r, err := i.internal.OpenReader(ctx)
	if err != nil {
		return 0, false, err
	}
	at, ok, err := r.Keyframe(n)
	if err = errors.Combine(err, r.Close()); err != nil {
		return 0, false, err
	}
	return at, ok, nil
}
