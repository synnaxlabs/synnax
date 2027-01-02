// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer

import (
	"context"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

type throttle struct {
	confluence.AbstractLinear[Response, Response]
	// fr and calculated buffer the frames of writers and of calculations. A client
	// takes a clock that only calculations name in a frame as a copy, so a frame that
	// joins the two hides or repeats the stamps of the clock.
	fr, calculated frame.Frame
	rate           telem.Rate
	// applied is the Applied of the buffered responses, which all carry the same total.
	applied int
	// update is the KeyUpdate of the buffered responses.
	update *framer.StreamerKeyUpdate
}

func newThrottle(cfg Config) responseSegment {
	return &throttle{rate: cfg.ThrottleRate}
}

func (t *throttle) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(t.Out)
	sCtx.Go(t.serve, o.Signal...)
}

// Run implements confluence.Runner.
func (t *throttle) Run(ctx context.Context) error {
	defer t.Out.Close()
	return t.serve(ctx)
}

func (t *throttle) serve(ctx context.Context) error {
	ticker := time.NewTicker(t.rate.Period().Duration())
	first := true
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := t.flush(ctx); err != nil {
				return err
			}
		case res, ok := <-t.In.Outlet():
			if open, err := t.handle(ctx, res, ok, &first); err != nil || !open {
				return err
			}
		}
	}
}

// flush sends each buffered frame that holds any samples with the Applied of the
// buffered responses, and starts new buffers. The frame of calculations goes last,
// after the inputs that they follow.
func (t *throttle) flush(ctx context.Context) error {
	if err := t.send(ctx, &t.fr, false); err != nil {
		return err
	}
	return t.send(ctx, &t.calculated, true)
}

func (t *throttle) send(ctx context.Context, fr *frame.Frame, aligned bool) error {
	if fr.Len() == 0 {
		return nil
	}
	if err := signal.SendUnderContext(
		ctx,
		t.Out.Inlet(),
		Response{
			Frame:     *fr,
			Aligned:   aligned,
			Applied:   t.applied,
			KeyUpdate: t.update,
		},
	); err != nil {
		return err
	}
	*fr = frame.Alloc(fr.Count())
	return nil
}

// handle forwards acks, missed markers, and the first empty response, and buffers the
// frame of any other response. It flushes the buffers before an ack, a missed marker,
// or a response whose Applied counts a key update that theirs does not, so a frame from
// before the update never takes its Applied. It returns false when the inlet is closed.
func (t *throttle) handle(
	ctx context.Context,
	res Response,
	ok bool,
	first *bool,
) (bool, error) {
	if !ok {
		return false, nil
	}
	if res.Ack || res.Missed {
		if err := t.flush(ctx); err != nil {
			return false, err
		}
		return true, signal.SendUnderContext(ctx, t.Out.Inlet(), res)
	}
	if *first && res.Frame.Empty() {
		*first = false
		if err := signal.SendUnderContext(ctx, t.Out.Inlet(), res); err != nil {
			return false, err
		}
	}
	if res.Applied > t.applied {
		if err := t.flush(ctx); err != nil {
			return false, err
		}
		t.applied, t.update = res.Applied, res.KeyUpdate
	}
	if res.Aligned {
		t.calculated = t.calculated.Extend(res.Frame)
	} else {
		t.fr = t.fr.Extend(res.Frame)
	}
	return true, nil
}
