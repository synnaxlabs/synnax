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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Samples dropped at the close of a stream writer", func() {
	var (
		host    testutil.Node
		data    channel.Channel
		handled chan error
	)
	BeforeEach(func(ctx SpecContext) {
		st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			InMemory:          new(true),
			PointerLogEnabled: new(true),
		}))
		DeferCleanup(func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) })
		DeferCleanup(StartRun(st.Run))
		handled = make(chan error, 10)
		host = testutil.NewNode(ctx, distribution.LayerConfig{
			Storage:      st,
			ErrorHandler: func(err error) { handled <- err },
		})
		idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
			{Name: "lovelace", IsIndex: true, DataType: telem.TimestampT},
		}))[0]
		data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{
			{Name: "babbage", DataType: telem.Int64T, LocalIndex: idx.LocalKey},
		}))[0]
	})
	// open starts a stream writer on data, which writes three samples that the index
	// has no stamps for.
	open := func(ctx SpecContext) (confluence.Inlet[writer.Request], signal.Context, func()) {
		GinkgoHelper()
		w := MustSucceed(host.Framer.NewStreamWriter(ctx, writer.Config{
			Keys:           channel.Keys{data.Key()},
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		in, out := confluencetestutil.Attach(w, 1)
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		in.Inlet() <- writer.Request{
			Command: writer.CommandWrite,
			Frame:   frame.NewUnary(data.Key(), telem.NewSeriesV[int64](1, 2, 3)),
		}
		Eventually(ctx, out.Outlet()).Should(Receive(SatisfyAll(
			HaveField("Authorized", BeTrue()),
			HaveField("Err", Succeed()),
		)))
		return in, sCtx, cancel
	}
	dropped := func() types.GomegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("count 3")),
			WithTransform(func(err error) cesium.ChannelKey {
				chErr, _ := errors.AsType[cesium.ChannelError](err)
				return chErr.Key
			}, Equal(cesium.ChannelKey(data.Key()))),
		)
	}

	It("Should pass the dropped samples to the error handler when the stream ends "+
		"with no close from its client", func(ctx SpecContext) {
		_, sCtx, cancel := open(ctx)
		cancel()
		Expect(sCtx.Wait()).To(dropped())
		Expect(handled).To(Receive(dropped()))
	})

	It("Should return the dropped samples only to a client that closes the stream",
		func(ctx SpecContext) {
			in, sCtx, _ := open(ctx)
			in.Close()
			Expect(sCtx.Wait()).To(dropped())
			Expect(handled).To(BeEmpty())
		})
})
