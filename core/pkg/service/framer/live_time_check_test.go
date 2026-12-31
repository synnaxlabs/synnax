// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the time of the samples of a stream", func() {
	// A log drops a sample with no time, and a plot draws it nowhere.
	DescribeTable("Should stream a time for each sample of a calculation on a live "+
		"channel", func(ctx SpecContext, chain int) {
		var (
			c    = openUseCore(ctx)
			live = c.create(ctx, channel.Channel{
				Handle: "live", DataType: telem.Float32T, Virtual: true,
			})
			calc = live
		)
		for i := range chain {
			calc = c.calculation(ctx, fmt.Sprintf("calc_%d", i), calc.Handle+" + 1")
		}
		s := c.stream(ctx, calc)
		w := MustSucceed(c.svc.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           channel.Keys{live.Key()},
			ControlSubject: testSubject,
		}))
		Expect(w.Write(
			frame.NewUnary(live.Key(), telem.NewSeriesV[float32](1, 2)),
		)).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		fr := s.next()
		out := fr.Get(calc.Key()).Series
		Expect(out).To(HaveLen(1))
		Expect(out[0].Len()).To(Equal(int64(2)))
		// A series on no clock has only the time range of its write.
		if out[0].Clock == 0 {
			Expect(out[0].TimeRange.IsZero()).To(BeFalse())
			return
		}
		times := fr.Get(channel.Key(out[0].Clock)).Series
		Expect(times).To(HaveLen(1))
		Expect(times[0].DataType).To(Equal(telem.TimestampT))
		Expect(times[0].AlignmentBounds()).To(Equal(out[0].AlignmentBounds()))
	},
		Entry("directly", 1),
		Entry("through another calculation", 2),
	)
	It("Should give each stamp of a channel once to a streamer that does not ask for "+
		"the live calculation of the channel", func(ctx SpecContext) {
		var (
			c    = openUseCore(ctx)
			data = c.stored(ctx, "data", telem.Float32T)
			// Another user views the calculation, so it runs.
			viewer = c.stream(ctx, c.calculation(ctx, "double", "data * 2"))
			script = c.streamKeys(ctx, data)
			w      = c.openWriter(ctx, "rig", 0, data)
			clock  = w.Clocks()[data[0]]
		)
		for i := range 3 {
			at := float64(2 * i)
			Expect(w.Write(framed(w, []telem.Series{
				telem.NewSeriesV(useStamp(at), useStamp(at+1)),
				telem.NewSeriesV[float32](1, 2),
			}, data))).To(BeTrue())
			viewer.next()
		}
		Expect(w.Close()).To(Succeed())
		var stamps, values int64
		for values < 6 {
			fr := script.next()
			stamps += fr.Get(clock).Len()
			values += fr.Get(data[0]).Len()
		}
		Expect(stamps).To(Equal(values))
		Consistently(script.responses, 50*time.Millisecond).ShouldNot(Receive())
	})
})
