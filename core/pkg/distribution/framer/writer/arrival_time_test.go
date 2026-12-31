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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arrival Time", func() {
	var host testutil.Node
	BeforeEach(func(ctx SpecContext) { host = testutil.NewNode(ctx) })

	// open opens a sync writer of the channels of groups that stamps them on arrival.
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
		groups ...channel.Keys,
	) *writer.Writer {
		GinkgoHelper()
		cfg := writer.Config{
			Start:          start,
			ArrivalTimed:   new(true),
			Sync:           new(true),
			ControlSubject: testSubject,
		}
		for _, group := range groups {
			cfg.Keys = append(cfg.Keys, group...)
		}
		if len(groups) > 1 {
			cfg.TimeGroups = groups
		}
		return MustOpen(host.Framer.OpenWriter(ctx, cfg))
	}
	// write writes the values from 1 to n to each of keys, for each n of counts.
	write := func(w *writer.Writer, keys channel.Keys, counts ...int) {
		GinkgoHelper()
		series := make([]telem.Series, len(keys))
		for i, n := range counts {
			values := make([]int64, n)
			for j := range values {
				values[j] = int64(j + 1)
			}
			series[i] = telem.NewSeries(values)
		}
		Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
	}
	stamps := func(ctx SpecContext, key channel.Key) []telem.TimeStamp {
		GinkgoHelper()
		return storedTimes(ctx, host.Storage.TS, cesium.ChannelKey(key))
	}

	It("Should stamp the samples of a frame on arrival, 1ns apart", func(
		ctx SpecContext,
	) {
		keys := createData(ctx, host, "arrival")
		before := telem.Now()
		w := open(ctx, 0, keys)
		write(w, keys, 3)
		MustCommit(w)
		after := telem.Now()
		ts := stamps(ctx, keys[0])
		Expect(ts).To(HaveLen(3))
		Expect(ts[0]).To(BeNumerically(">=", before))
		Expect(ts[0]).To(BeNumerically("<=", after))
		Expect(ts).To(Equal([]telem.TimeStamp{ts[0], ts[0] + 1, ts[0] + 2}))
	})

	It("Should stamp 1ns after a Start that is later than now, then 1ns after its "+
		"last stamp", func(ctx SpecContext) {
		keys := createData(ctx, host, "arrival_start")
		start := telem.Now().Add(telem.Hour)
		w := open(ctx, start, keys)
		write(w, keys, 2)
		write(w, keys, 2)
		MustCommit(w)
		Expect(stamps(ctx, keys[0])).To(Equal(
			[]telem.TimeStamp{start + 1, start + 2, start + 3, start + 4},
		))
	})

	It("Should give the channels of one group one time", func(ctx SpecContext) {
		keys := createData(ctx, host, "arrival_a", "arrival_b")
		w := open(ctx, 0, keys)
		write(w, keys, 3, 3)
		MustCommit(w)
		first := stamps(ctx, keys[0])
		Expect(first).To(HaveLen(3))
		Expect(stamps(ctx, keys[1])).To(Equal(first))
	})

	It("Should stamp each group for its own number of samples, from one arrival", func(
		ctx SpecContext,
	) {
		keys := createData(ctx, host, "arrival_short", "arrival_long")
		w := open(ctx, 0, keys[:1], keys[1:])
		write(w, keys, 3, 4)
		MustCommit(w)
		long := stamps(ctx, keys[1])
		Expect(long).To(HaveLen(4))
		Expect(stamps(ctx, keys[0])).To(Equal(long[:3]))
	})

	It("Should stamp a stored channel beside a virtual one", func(ctx SpecContext) {
		stored := createData(ctx, host, "arrival_stored")[0]
		virtual := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
			{Name: "arrival_virtual", DataType: telem.Int64T, Virtual: true},
		}))[0].Key()
		keys := channel.Keys{stored, virtual}
		w := open(ctx, 0, keys)
		write(w, keys, 3, 2)
		MustCommit(w)
		Expect(stamps(ctx, stored)).To(HaveLen(3))
	})

	It("Should stream the samples with the time range of their stamps",
		func(ctx SpecContext) {
			keys := createData(ctx, host, "arrival_streamed")
			w := open(ctx, 0, keys)
			streamer := MustSucceed(host.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			_, out := confluencetestutil.Attach(streamer, 2)
			sCtx, cancel := signal.WithCancel(ctx)
			streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferClose(signal.NewHardShutdown(sCtx, cancel))
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			write(w, keys, 3)
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			clock := w.Clocks()[keys[0]]
			times := res.Frame.Get(clock).Series
			Expect(times).To(HaveLen(1))
			Expect(times[0].Clock).To(Equal(cesium.ChannelKey(clock)))
			want := telem.TimeRange{
				Start: times[0].ValueAt[telem.TimeStamp](0),
				End:   times[0].ValueAt[telem.TimeStamp](-1) + 1,
			}
			Expect(want.Start).ToNot(BeZero())
			Expect(times[0].TimeRange).To(Equal(want))
			data := res.Frame.Get(keys[0]).Series
			Expect(data).To(HaveLen(1))
			Expect(data[0].TimeRange).To(Equal(want))
		},
	)
})
