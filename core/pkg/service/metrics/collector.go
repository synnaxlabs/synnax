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
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

type collector struct {
	confluence.AbstractUnarySource[framer.WriterRequest]
	stop      <-chan struct{}
	ins       alamos.Instrumentation
	metrics   []metric
	interval  time.Duration
	newTicker func(time.Duration) (<-chan time.Time, func())
}

var _ confluence.Source[framer.WriterRequest] = (*collector)(nil)

func (c *collector) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(c.Out)
	sCtx.Go(func(ctx context.Context) error {
		ticks, stopTicker := c.newTicker(c.interval)
		defer stopTicker()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-c.stop:
				return nil
			case <-ticks:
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
						// The writer refuses a frame that skips one of its channels.
						value = float32(math.NaN())
					}
					fr = fr.Append(metric.ch.Key(), telem.NewSeriesV(value))
				}
				if err := signal.SendUnderContext(
					ctx,
					c.Out.Inlet(),
					framer.WriterRequest{Command: framer.WriterCommandWrite, Frame: fr},
				); err != nil {
					return err
				}
			}
		}
	}, o.Signal...)
}
