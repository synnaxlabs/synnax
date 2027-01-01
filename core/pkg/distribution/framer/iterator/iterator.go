// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package iterator reads historical telemetry from channels in the distribution layer.
// It gives a method-based iterator and a stream iterator for pipelines.
package iterator

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

type StreamIterator = confluence.Segment[Request, Response]

// ErrClosed is returned by Error when the Iterator has been closed.
var ErrClosed = errors.New("iterator closed")

// Iterator runs one command at a time on a StreamIterator. It is not safe for
// concurrent use.
type Iterator struct {
	pipeline Pipeline
	value    []Response
	frames   []frame.Frame
}

// New starts stream and returns an Iterator over it, which the caller must close. The
// Iterator stops when ctx ends, so ctx must outlive every use of it. A panic of stream
// stops the Iterator with an error.
func New(
	ctx context.Context,
	stream StreamIterator,
	ins alamos.Instrumentation,
) *Iterator {
	sCtx, cancel := signal.WithCancel(ctx, signal.WithInstrumentation(ins))
	req := confluence.NewStream[Request]()
	// One slot lets the stream read its next chunk while the caller takes the last.
	res := confluence.NewStream[Response](1)
	stream.InFrom(req)
	stream.OutTo(res)
	stream.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	return &Iterator{pipeline: Pipeline{
		Requests:  req,
		Responses: res,
		Shutdown:  cancel,
		WaitGroup: sCtx,
	}}
}

// Next reads all channel data occupying the next span of time. Returns true if the view
// of the Iterator holds any valid segments.
func (i *Iterator) Next(span telem.TimeSpan) bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandNext, Span: span}).Ack
}

// Prev reads all channel data occupying the previous span of time. Returns true if the
// view of the Iterator holds any valid segments.
func (i *Iterator) Prev(span telem.TimeSpan) bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandPrev, Span: span}).Ack
}

// SeekFirst seeks the Iterator the start of the Iterator range. Returns true if the
// view of the Iterator holds any valid segments.
func (i *Iterator) SeekFirst() bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandSeekFirst}).Ack
}

// SeekLast seeks the Iterator the end of the Iterator range. Returns true if the view
// of the Iterator holds any valid segments.
func (i *Iterator) SeekLast() bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandSeekLast}).Ack
}

// SeekLE seeks the Iterator to the first whose timestamp is less than or equal to the
// given timestamp. Returns true if the view of the Iterator holds any valid segments.
func (i *Iterator) SeekLE(stamp telem.TimeStamp) bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandSeekLE, Stamp: stamp}).Ack
}

// SeekGE seeks the Iterator to the first whose timestamp is greater than the given
// timestamp. Returns true if the view of the Iterator holds any valid segments.
func (i *Iterator) SeekGE(stamp telem.TimeStamp) bool {
	i.value = i.value[:0]
	return i.exec(Request{Command: CommandSeekGE, Stamp: stamp}).Ack
}

// Valid returns true if the Iterator is pointing at valid data and is error free.
func (i *Iterator) Valid() bool {
	return i.exec(Request{Command: CommandValid}).Ack
}

// Error returns any errors accumulated during the iterators lifetime.
func (i *Iterator) Error() error {
	return i.exec(Request{Command: CommandError}).Error
}

// Close closes the Iterator, ensuring that all in-progress reads complete before
// closing the Source outlet. It returns the error that stopped the iterator, unless a
// seek or SetBounds has cleared it since. Closing a closed iterator returns nil, every
// other method returns false, and Error returns ErrClosed. All iterators must be
// Closed, or the distribution layer will panic.
func (i *Iterator) Close() error { return i.pipeline.Close() }

// SetBounds sets the lower and upper bounds of the Iterator.
func (i *Iterator) SetBounds(bounds telem.TimeRange) bool {
	return i.exec(Request{Command: CommandSetBounds, Bounds: bounds}).Ack
}

// Value returns the data of the last Next or Prev, or no data after a seek.
func (i *Iterator) Value() frame.Frame {
	i.frames = i.frames[:0]
	for _, v := range i.value {
		i.frames = append(i.frames, v.Frame)
	}
	return frame.Merge(i.frames)
}

func (i *Iterator) exec(req Request) Response {
	return i.pipeline.Exec(req, func(res Response) error {
		i.value = append(i.value, res)
		return nil
	})
}
