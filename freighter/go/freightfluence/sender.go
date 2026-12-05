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
	"github.com/synnaxlabs/x/address"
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
	// Merged, when set, is a second source of messages. Sender sends each of them
	// between the messages of the inlet, so the stream keeps one writer.
	Merged <-chan M
	confluence.UnarySink[M]
}

// Flow implements Flow.
func (s *Sender[M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	ctx.Go(s.send, confluence.NewOptions(opts).Signal...)
}

func (s *Sender[M]) send(ctx context.Context) (err error) {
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
	merged := s.Merged
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-keepAlive:
			if err = s.sendMsg(s.NewKeepAlive()); err != nil {
				return err
			}
		case res, ok := <-s.In.Outlet():
			if !ok {
				return nil
			}
			if err = s.sendMsg(res); err != nil {
				return err
			}
		case res, ok := <-merged:
			if !ok {
				merged = nil
				continue
			}
			if err = s.sendMsg(res); err != nil {
				return err
			}
		}
	}
}

// sendMsg sends one message, translating a closed stream into context.Canceled so
// closure is not treated as a routine failure.
func (s *Sender[M]) sendMsg(msg M) error {
	if err := s.Sender.Send(msg); err != nil {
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
	confluence.UnarySink[I]
}

// Flow implements the Flow interface.
func (s *TransformSender[I, M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	ctx.Go(s.send, confluence.NewOptions(opts).Signal...)
}

func (s *TransformSender[I, M]) send(ctx context.Context) (err error) {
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
			if sErr := s.Sender.Send(tRes); sErr != nil {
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

type MapTargetedSender[M freighter.Payload] map[address.Address]freighter.StreamSenderCloser[M]

func (s MapTargetedSender[M]) Send(
	_ context.Context,
	target address.Address,
	msg M,
) error {
	sender, ok := s[target]
	if !ok {
		return address.NewTargetNotFoundError(target)
	}
	return sender.Send(msg)
}

func (s MapTargetedSender[M]) Close() error {
	var err error
	for _, s := range s {
		err = errors.Join(err, s.CloseSend())
	}
	return err
}

// BatchSwitchSender wraps a map of freighter.StreamSenderCloser to provide a confluence
// compatible interface for sending messages over a network freighter. BatchSwitchSender
// receives a batch of values, resolves their target addresses through a
// BatchSwitchFunc, and sends them on their merry way.
type BatchSwitchSender[I, O freighter.Payload] struct {
	Senders MapTargetedSender[O]
	Switch  confluence.BatchSwitchFunc[I, O]
	confluence.UnarySink[I]
}

func (bsw *BatchSwitchSender[I, O]) Flow(
	ctx signal.Context,
	opts ...confluence.Option,
) {
	ctx.Go(bsw.send, confluence.NewOptions(opts).Signal...)
}

func (bsw *BatchSwitchSender[I, O]) send(ctx context.Context) (err error) {
	addrMap := make(map[address.Address]O)
	defer func() {
		err = errors.Combine(bsw.Senders.Close(), err)
	}()
o:
	for {
		select {
		case <-ctx.Done():
			err = ctx.Err()
			break o
		case msg, ok := <-bsw.In.Outlet():
			if !ok {
				break o
			}
			clear(addrMap)
			if err = bsw.Switch(ctx, msg, addrMap); err != nil {
				return err
			}
			for target, batch := range addrMap {
				sErr := bsw.Senders.Send(ctx, target, batch)
				if sErr != nil {
					if errors.Is(sErr, freighter.ErrStreamClosed) {
						return context.Canceled
					}
					return sErr
				}
			}
		}
	}
	return err
}
