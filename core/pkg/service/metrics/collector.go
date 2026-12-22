// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics

import (
	"context"
	"math"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// collector collects each metric on an interval, and writes the values as one frame.
type collector struct {
	ins       alamos.Instrumentation
	metrics   []metric
	interval  time.Duration
	newTicker func(time.Duration) (<-chan time.Time, func())
	out       confluence.Inlet[framer.WriterRequest]
	// stopped closes when the writer that reads out stops.
	stopped <-chan struct{}
}

// run collects metrics until ctx ends or the writer stops, then closes out. It sends
// each frame it collected, unless the writer stopped.
func (c *collector) run(ctx context.Context) {
	defer c.out.Close()
	ticks, stopTicker := c.newTicker(c.interval)
	defer stopTicker()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopped:
			return
		case <-ticks:
			select {
			case c.out.Inlet() <- framer.WriterRequest{
				Command: framer.WriterCommandWrite,
				Frame:   c.collect(),
			}:
			case <-c.stopped:
				return
			}
		}
	}
}

// collect returns a frame with the current value of each metric.
func (c *collector) collect() framer.Frame {
	var fr framer.Frame
	fr.Grow(len(c.metrics))
	for _, metric := range c.metrics {
		value, err := metric.collect()
		if err != nil {
			c.ins.L.Warn(
				"failed to collect metric from host",
				zap.Error(err),
				zap.String("name", metric.ch.Name),
			)
			// A frame that skips a channel with an index fails the writer, and a
			// channel with no index that frames often skip moves to another clock.
			value = float32(math.NaN())
		}
		fr = fr.Append(metric.ch.Key(), telem.NewSeriesV(value))
	}
	return fr
}
