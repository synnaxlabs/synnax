// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freightfluence_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/freightfluence"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
)

// recordingSender keeps the values that it sends, and counts the calls to CloseSend.
type recordingSender struct {
	sent   []int
	closes int
}

func (r *recordingSender) Send(v int) error {
	r.sent = append(r.sent, v)
	return nil
}

func (r *recordingSender) CloseSend() error {
	r.closes++
	return nil
}

type (
	sourceRunner interface {
		confluence.Source[int]
		confluence.Runner
	}
	sinkRunner interface {
		confluence.Sink[int]
		confluence.Runner
	}
)

func double(_ context.Context, v int) (int, bool, error) { return v * 2, v != 3, nil }

func newReceiver(r freighter.StreamReceiver[int]) sourceRunner {
	return &freightfluence.Receiver[int]{Receiver: r}
}

func newTransformReceiver(r freighter.StreamReceiver[int]) sourceRunner {
	return &freightfluence.TransformReceiver[int, int]{Receiver: r, Transform: double}
}

func newSender(s freighter.StreamSenderCloser[int]) sinkRunner {
	return &freightfluence.Sender[int]{Sender: s}
}

func newTransformSender(s freighter.StreamSenderCloser[int]) sinkRunner {
	return &freightfluence.TransformSender[int, int]{Sender: s, Transform: double}
}

var _ = Describe("Run", func() {
	DescribeTable("Should receive until the stream ends, then close its output",
		func(
			ctx SpecContext,
			newSource func(freighter.StreamReceiver[int]) sourceRunner,
			expected []int,
		) {
			source := newSource(&sliceReceiver{values: []int{1, 2, 3, 4}})
			output := confluence.NewStream[int](4)
			source.OutTo(output)
			Expect(source.Run(ctx)).To(Succeed())
			var received []int
			for v := range output.Outlet() {
				received = append(received, v)
			}
			Expect(received).To(Equal(expected))
		},
		Entry("Receiver", newReceiver, []int{1, 2, 3, 4}),
		Entry("TransformReceiver", newTransformReceiver, []int{2, 4, 8}),
	)
	DescribeTable("Should close its output when the stream fails",
		func(
			ctx SpecContext,
			newSource func(freighter.StreamReceiver[int]) sourceRunner,
		) {
			failed := errors.New("failed")
			source := newSource(&errReceiver{recvErr: failed})
			output := confluence.NewStream[int]()
			source.OutTo(output)
			Expect(source.Run(ctx)).To(MatchError(failed))
			Expect(output.Outlet()).To(BeClosed())
		},
		Entry("Receiver", newReceiver),
		Entry("TransformReceiver", newTransformReceiver),
	)
	DescribeTable("Should send until its input closes, then close the sending side",
		func(
			ctx SpecContext,
			newSink func(freighter.StreamSenderCloser[int]) sinkRunner,
			expected []int,
		) {
			stream := &recordingSender{}
			sink := newSink(stream)
			input := confluence.NewStream[int](4)
			sink.InFrom(input)
			for v := range 4 {
				input.Inlet() <- v + 1
			}
			input.Close()
			Expect(sink.Run(ctx)).To(Succeed())
			Expect(stream.sent).To(Equal(expected))
			Expect(stream.closes).To(Equal(1))
		},
		Entry("Sender", newSender, []int{1, 2, 3, 4}),
		Entry("TransformSender", newTransformSender, []int{2, 4, 8}),
	)
	DescribeTable("Should close the sending side when its context ends",
		func(
			ctx SpecContext,
			newSink func(freighter.StreamSenderCloser[int]) sinkRunner,
		) {
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			stream := &recordingSender{}
			sink := newSink(stream)
			sink.InFrom(confluence.NewStream[int]())
			Expect(sink.Run(canceled)).To(MatchError(context.Canceled))
			Expect(stream.closes).To(Equal(1))
		},
		Entry("Sender", newSender),
		Entry("TransformSender", newTransformSender),
	)
})
