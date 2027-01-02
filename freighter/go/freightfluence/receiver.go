// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freightfluence

import (
	"context"
	"io"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

// Receiver wraps freighter.StreamReceiver to provide a confluence compatible interface
// for receiving messages from a network freighter.
type Receiver[M freighter.Payload] struct {
	Receiver freighter.StreamReceiver[M]
	confluence.AbstractUnarySource[M]
}

// Flow implements Flow.
func (r *Receiver[M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	fo := confluence.NewOptions(opts)
	fo.AttachClosables(r.Out)
	ctx.Go(r.receive, fo.Signal...)
}

// Run sends each message of the stream to its output until the stream ends or ctx ends.
// It closes the output on return. A closed stream returns context.Canceled.
func (r *Receiver[M]) Run(ctx context.Context) error {
	defer r.Out.Close()
	return r.receive(ctx)
}

func (r *Receiver[M]) receive(ctx context.Context) error {
	return receiveEach(ctx, r.Receiver, func(msg M) error {
		return signal.SendUnderContext(ctx, r.Out.Inlet(), msg)
	})
}

type TransformReceiver[I confluence.Value, M freighter.Payload] struct {
	Receiver freighter.StreamReceiver[M]
	confluence.AbstractUnarySource[I]
	Transform confluence.TransformFunc[M, I]
}

// Flow implements Flow.
func (r *TransformReceiver[I, M]) Flow(ctx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(r.Out)
	ctx.Go(r.receive, o.Signal...)
}

// Run transforms each message of the stream and sends the result to its output until
// the stream ends, the transform fails, or ctx ends. It closes the output on return. A
// closed stream returns context.Canceled.
func (r *TransformReceiver[I, M]) Run(ctx context.Context) error {
	defer r.Out.Close()
	return r.receive(ctx)
}

func (r *TransformReceiver[I, M]) receive(ctx context.Context) error {
	return receiveEach(ctx, r.Receiver, func(msg M) error {
		tRes, ok, err := r.Transform(ctx, msg)
		if err != nil || !ok {
			return err
		}
		return signal.SendUnderContext(ctx, r.Out.Inlet(), tRes)
	})
}

// receiveEach calls f with each message that r receives until r returns io.EOF, r or f
// returns an error, or ctx is done. A closed stream returns context.Canceled.
func receiveEach[M freighter.Payload](
	ctx context.Context,
	r freighter.StreamReceiver[M],
	f func(M) error,
) error {
	results := receiveUnderContext(ctx, r)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case res := <-results:
			if errors.Is(res.err, io.EOF) {
				return nil
			}
			if errors.Is(res.err, freighter.ErrStreamClosed) {
				return context.Canceled
			}
			if res.err != nil {
				return res.err
			}
			if err := f(res.msg); err != nil {
				return err
			}
		}
	}
}

type received[M freighter.Payload] struct {
	msg M
	err error
}

// receiveUnderContext calls r.Receive on its own goroutine and sends each result on the
// returned channel, so a receiver can exit while Receive blocks. The goroutine exits
// after the first error, or when ctx is done and Receive returns.
func receiveUnderContext[M freighter.Payload](
	ctx context.Context,
	r freighter.StreamReceiver[M],
) <-chan received[M] {
	results := make(chan received[M])
	go func() {
		for {
			msg, err := r.Receive(ctx)
			select {
			case results <- received[M]{msg: msg, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return results
}
