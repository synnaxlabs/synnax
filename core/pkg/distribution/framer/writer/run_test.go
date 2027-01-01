// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Run", func() {
	var (
		host   testutil.Node
		cfg    writer.Config
		stored = channel.Channel{Name: "run_stored", DataType: telem.Int64T}
		free   = channel.Channel{
			Name:     "run_free",
			Virtual:  true,
			RawKey:   channel.FreeKey,
			DataType: telem.Int64T,
		}
	)
	// open opens a stream writer of ch, and returns its Run and the clock of ch.
	open := func(
		ctx context.Context,
		ch channel.Channel,
	) (confluence.Runner, writer.StreamWriter, channel.Key) {
		GinkgoHelper()
		host = testutil.NewNode(ctx)
		created := MustSucceed(host.CreateChannels(ctx, []channel.Channel{ch}))
		cfg = writer.Config{
			Keys:           testutil.ChannelKeys(created),
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}
		stream, clocks := MustSucceed2(host.Framer.NewTimedStreamWriter(ctx, cfg))
		runner, ok := stream.(confluence.Runner)
		Expect(ok).To(BeTrue())
		return runner, stream, clocks[created[0].Key()]
	}
	DescribeTable("Should answer each request, then close its output",
		func(ctx SpecContext, ch channel.Channel) {
			runner, stream, clock := open(ctx, ch)
			fr := frame.NewUnary(cfg.Keys[0], telem.NewSeriesV[int64](1))
			if clock != 0 {
				fr = fr.Append(clock, telem.NewSeriesSecondsTSV(10))
			}
			requests, responses := confluencetestutil.Attach(stream, 2)
			requests.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: fr}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
			requests.Close()
			Expect(runner.Run(ctx)).To(Succeed())
			for _, command := range []writer.Command{
				writer.CommandWrite,
				writer.CommandCommit,
			} {
				var res writer.Response
				Expect(responses.Outlet()).To(Receive(&res))
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(res.Command).To(Equal(command))
				Expect(res.Authorized).To(BeTrue())
			}
			Expect(responses.Outlet()).To(BeClosed())
		},
		Entry("stored channel", stored),
		Entry("free channel", free),
	)
	It("Should deliver every response of a writer that failed",
		func(ctx SpecContext) {
			runner, stream, _ := open(ctx, stored)
			requests := confluence.NewStream[writer.Request](2)
			responses := confluence.NewStream[writer.Response]()
			stream.InFrom(requests)
			stream.OutTo(responses)
			requests.Inlet() <- writer.Request{Command: writer.Command(99)}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
			requests.Close()
			ended := make(chan error, 1)
			go func() { ended <- runner.Run(ctx) }()
			By("Failing before the client reads a response")
			Consistently(ended).ShouldNot(Receive())
			for _, command := range []writer.Command{99, writer.CommandCommit} {
				var res writer.Response
				Eventually(responses.Outlet()).Should(Receive(&res))
				Expect(res.Command).To(Equal(command))
				Expect(res.Err).To(MatchError(validate.ErrValidation))
			}
			Eventually(responses.Outlet()).Should(BeClosed())
			Eventually(ended).Should(Receive(MatchError(validate.ErrValidation)))
		})
	It("Should release its channels when its context ends", func(ctx SpecContext) {
		runner, stream, _ := open(ctx, stored)
		_, responses := confluencetestutil.Attach(stream)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(runner.Run(canceled)).To(MatchError(context.Canceled))
		Expect(responses.Outlet()).To(BeClosed())
		By("Opening a second writer at the same time")
		w := MustSucceed(host.Framer.OpenWriter(ctx, cfg))
		Expect(w.Close()).To(Succeed())
	})
})
