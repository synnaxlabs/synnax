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
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
)

type transform struct {
	confluence.AbstractLinear[framer.StreamerResponse, framer.WriterRequest]
	streamerRequests confluence.Inlet[framer.StreamerRequest]
	report           calculator.Report
	calculators      calculator.Group
	// opened closes on the source streamer's open ack, the first response.
	opened chan struct{}
	// start closes when the calculators can run.
	start <-chan struct{}
}

var _ confluence.Segment[framer.StreamerResponse, framer.WriterRequest] = (*transform)(
	nil,
)

func (g *transform) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(g.Out)
	sCtx.Go(func(ctx context.Context) error {
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		for {
			fr, ok, err := g.next(ctx, timer)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			if g.opened != nil {
				close(g.opened)
				g.opened = nil
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-g.start:
				}
				continue
			}
			if err := g.step(ctx, fr); err != nil {
				return err
			}
		}
	}, o.Signal...)
}

// next returns the next frame, or an empty one when a calculator is due before a frame
// arrives. ok is false once the input closes. It uses timer to wait.
func (g *transform) next(
	ctx context.Context,
	timer *time.Timer,
) (fr framer.Frame, ok bool, err error) {
	var (
		due <-chan time.Time
		req framer.StreamerResponse
	)
	// Another transform can still run the calculators until start closes.
	if g.opened == nil {
		if wait, waits := g.calculators.Wait(); waits {
			timer.Reset(wait.Duration())
			due = timer.C
		}
	}
	select {
	case <-ctx.Done():
		return framer.Frame{}, false, ctx.Err()
	case <-due:
		// A frame that waits can hold samples of the input that seems to have stopped,
		// so it goes first.
		select {
		case req, ok = <-g.In.Outlet():
		default:
			return framer.Frame{}, true, nil
		}
	case req, ok = <-g.In.Outlet():
	}
	return req.Frame, ok, nil
}

// step runs the calculators on input and sends what they wrote.
func (g *transform) step(ctx context.Context, input framer.Frame) error {
	output, changed := g.calculators.Next(ctx, input, g.report)
	if !changed {
		return nil
	}
	return signal.SendUnderContext(ctx, g.Out.Inlet(), framer.WriterRequest{
		Command: framer.WriterCommandWrite,
		Frame:   output,
	})
}
