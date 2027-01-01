// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"sync"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
)

// streamFunc opens the stream route at path on the other Core, with messages that codec
// encodes. ctx ends the stream.
type streamFunc = func(
	ctx context.Context,
	path string,
	codec http.Codec,
) (freighter.ClientStream[Request, Response], error)

// Dialed holds streams that opened before their Writers, so that such a Writer opens in
// one round trip. Nothing reads a stream before its Writer does, so Dial one only for a
// Writer that opens soon. It is safe for concurrent use. The caller must close it.
type Dialed struct {
	stream streamFunc
	mu     sync.Mutex
	ready  []dialedStream
}

type dialedStream struct {
	freighter.ClientStream[Request, Response]
	codec *dialedCodec
	end   context.CancelFunc
}

// dialedCodec is a frameCodec that gets the channels of its frames after the stream
// opened. Only a write needs them.
type dialedCodec struct{ frameCodec }

// NewDialed returns a Dialed that opens streams with stream, and holds none.
func NewDialed(stream streamFunc) *Dialed { return &Dialed{stream: stream} }

// Dial opens a stream for a later call of Stream. The end of ctx ends only Dial, not a
// stream that it opened.
func (d *Dialed) Dial(ctx context.Context) error {
	sCtx, end := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, end)
	c := &dialedCodec{}
	stream, err := d.stream(sCtx, path, c)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		end()
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ready = append(d.ready, dialedStream{ClientStream: stream, codec: c, end: end})
	return nil
}

// Stream is the Stream of a Config. It gives a stream of Dial, or opens one when none
// is
// left.
func (d *Dialed) Stream(
	ctx context.Context,
	path string,
	with http.Codec,
) (freighter.ClientStream[Request, Response], error) {
	s, ok := d.take()
	if !ok {
		return d.stream(ctx, path, with)
	}
	c, ok := with.(frameCodec)
	if !ok {
		s.end()
		return nil, errors.Newf("a dialed stream cannot use a codec of type %T", with)
	}
	s.codec.frame = c.frame
	context.AfterFunc(ctx, s.end)
	return s, nil
}

func (d *Dialed) take() (s dialedStream, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.ready) == 0 {
		return s, false
	}
	s, d.ready = d.ready[0], d.ready[1:]
	return s, true
}

// Close ends each stream that no Writer took.
func (d *Dialed) Close() {
	for s, ok := d.take(); ok; s, ok = d.take() {
		s.end()
	}
}
