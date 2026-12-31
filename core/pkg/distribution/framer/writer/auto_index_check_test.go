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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arrival time check", func() {
	var host testutil.Node
	BeforeEach(func(ctx SpecContext) { host = testutil.NewNode(ctx) })

	// open opens an arrival timed writer from start on a stored channel, and returns
	// the channel and the writer.
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
	) (channel.Key, *writer.Writer) {
		GinkgoHelper()
		data := createData(ctx, host, "check_data")[0]
		w := MustOpen(host.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{data},
			Start:          start,
			ArrivalTimed:   new(true),
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		return data, w
	}

	write := func(w *writer.Writer, data channel.Key, values ...int64) {
		GinkgoHelper()
		Expect(w.Write(frame.NewUnary(data, telem.NewSeriesV(values...)))).
			To(BeTrue())
	}

	stamps := func(ctx SpecContext, data channel.Key) []telem.TimeStamp {
		GinkgoHelper()
		return storedTimes(ctx, host.Storage.TS, cesium.ChannelKey(data))
	}

	It("Should stamp 1 ns after a Start later than the host clock, then 1 ns after "+
		"its last stamp", func(ctx SpecContext) {
		start := telem.Now().Add(telem.Hour)
		data, w := open(ctx, start)
		write(w, data, 1, 2, 3)
		write(w, data, 4, 5)
		MustCommit(w)
		Expect(stamps(ctx, data)).To(Equal([]telem.TimeStamp{
			start + 1, start + 2, start + 3, start + 4, start + 5,
		}))
	})

	It("Should stamp from the host clock when Start and its last stamp are "+
		"earlier", func(ctx SpecContext) {
		data, w := open(ctx, telem.SecondTS)
		before := telem.Now()
		write(w, data, 1, 2)
		between := telem.Now()
		write(w, data, 3)
		after := telem.Now()
		MustCommit(w)
		ts := stamps(ctx, data)
		Expect(ts).To(HaveLen(3))
		Expect(ts[0]).To(BeNumerically(">=", before))
		Expect(ts[1]).To(Equal(ts[0] + 1))
		Expect(ts[2]).To(BeNumerically(">=", between))
		// A coarse clock can read one time for before, between, and after, so the
		// stamp can follow ts[1] by 1 ns to after+2.
		Expect(ts[2]).To(BeNumerically("<=", after+2))
	})
})
