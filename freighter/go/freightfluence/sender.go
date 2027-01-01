// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package freightfluence connects Freighter streams to confluence pipelines. Its
// senders and receivers act as confluence segments that write to and read from a
// stream.
package freightfluence

import (
	"context"
	"time"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

// Sender wraps freighter.StreamSenderCloser to provide a confluence compatible
// interface for sending messages over a network freighter.
type Sender[M freighter.Payload] struct {
	Sender freighter.StreamSenderCloser[M]
	// KeepAliveInterval, when positive, emits NewKeepAlive() on this cadence so the
	// peer can detect a silently dead connection. Zero disables keep-alives.
	KeepAliveInterval time.Duration
	// NewKeepAlive constructs the message emitted every KeepAliveInterval. Required
	// when KeepAliveInterval is positive.
	NewKeepAlive func() M
	confluence.AbstractUnarySink[M]
}

// Flow implements Flow.
func (s *Sender[M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	ctx.Go(s.Run, confluence.NewOptions(opts).Signal...)
}

// Run sends each value of its input until the input closes, a send fails, or ctx ends.
// It closes the sending side of the stream on return. A closed stream returns
// context.Canceled.
func (s *Sender[M]) Run(ctx context.Context) (err error) {
	defer func() {
		err = errors.Combine(s.Sender.CloseSend(), err)
	}()
	// A nil channel never fires, so the keep-alive case is inert when disabled.
	var keepAlive <-chan time.Time
	if s.KeepAliveInterval > 0 {
		if s.NewKeepAlive == nil {
			return errors.New("keep-alive interval set without a message constructor")
		}
		ticker := time.NewTicker(s.KeepAliveInterval)
		defer ticker.Stop()
		keepAlive = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-keepAlive:
			if err = s.sendMsg(ctx, s.NewKeepAlive()); err != nil {
				return err
			}
		case res, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			if err = s.sendMsg(ctx, res); err != nil {
				return err
			}
		}
	}
}

// sendMsg sends one message, translating a closed stream into context.Canceled so
// closure is not treated as a routine failure.
func (s *Sender[M]) sendMsg(ctx context.Context, msg M) error {
	if err := s.Sender.Send(ctx, msg); err != nil {
		if errors.Is(err, freighter.ErrStreamClosed) {
			return context.Canceled
		}
		return err
	}
	return nil
}

// TransformSender wraps freighter.StreamSenderCloser to provide a confluence compatible
// interface for sending messages over a network freighter. TransformSender adds
// a transform function to the Sender. This is particularly useful in cases
// where network message types are different from the message types used by the
// rest of a program.
type TransformSender[I confluence.Value, M freighter.Payload] struct {
	Sender    freighter.StreamSenderCloser[M]
	Transform confluence.TransformFunc[I, M]
	confluence.AbstractUnarySink[I]
}

// Flow implements the Flow interface.
func (s *TransformSender[I, M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	ctx.Go(s.Run, confluence.NewOptions(opts).Signal...)
}

// Run transforms and sends each value of its input until the input closes, the
// transform or a send fails, or ctx ends. It closes the sending side of the stream on
// return. A closed stream returns context.Canceled.
func (s *TransformSender[I, M]) Run(ctx context.Context) (err error) {
	defer func() {
		err = errors.Combine(s.Sender.CloseSend(), err)
	}()
o:
	for {
		select {
		case <-ctx.Done():
			err = ctx.Err()
			break o
		case res, ok := <-s.In.Outlet():
			if !ok {
				break o
			}
			tRes, shouldSend, tErr := s.Transform(ctx, res)
			if tErr != nil {
				err = tErr
				break o
			}
			if !shouldSend {
				continue o
			}
			if sErr := s.Sender.Send(ctx, tRes); sErr != nil {
				if errors.Is(sErr, freighter.ErrStreamClosed) {
					err = context.Canceled
				} else {
					err = sErr
				}
				break o
			}
		}
	}
	return err
}
