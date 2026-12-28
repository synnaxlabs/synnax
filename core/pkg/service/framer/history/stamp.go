// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package history

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// stampAfter is the calculation.StampAfter of the samples that the Framer stores. It
// logs a failed read.
func (c *coalescer) stampAfter(
	ctx context.Context,
	key channel.Key,
	at telem.TimeStamp,
	n int64,
) (telem.TimeStamp, error) {
	stamp, err := readStampAfter(ctx, c.cfg.Framer, key, at, n)
	if errors.Is(err, query.ErrNotFound) {
		return telem.TimeStampMax, nil
	}
	if err != nil && ctx.Err() == nil {
		c.cfg.L.Warn(
			"failed to read the samples of a channel after a change to its history",
			zap.Uint32("channel", uint32(key)),
			zap.Error(err),
		)
	}
	return stamp, err
}

func readStampAfter(
	ctx context.Context,
	frm *framer.Service,
	key channel.Key,
	at telem.TimeStamp,
	n int64,
) (telem.TimeStamp, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{key},
		Bounds:    telem.TimeRange{Start: at, End: telem.TimeStampMax},
		ChunkSize: n,
	})
	if err != nil {
		return 0, err
	}
	stamp, left := telem.TimeStampMax, n
	for ok := it.SeekFirst(); ok && left > 0; {
		if ok = it.Next(framer.IteratorAutoSpan); !ok {
			break
		}
		fr := it.Value()
		for i, times := range fr.Times() {
			if fr.RawKeyAt(i) != key {
				continue
			}
			if count := times.Len(); count < left {
				left -= count
				continue
			}
			stamp, left = times.ValueAt[telem.TimeStamp](int(left-1)), 0
			break
		}
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return 0, err
	}
	return stamp, nil
}
