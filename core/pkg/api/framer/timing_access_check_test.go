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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A subject that may read a channel may read the times of its samples.
var _ = Describe("Check: the time of a calculation of several inputs", func() {
	// task creates a channel, and writes values to it on a clock of its own from the
	// second first on. It returns the channel and the clock.
	task := func(
		ctx SpecContext,
		first telem.TimeStamp,
		values ...float64,
	) (channel.Channel, channel.Key) {
		GinkgoHelper()
		data := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		stamps := make([]telem.TimeStamp, len(values))
		for i := range stamps {
			stamps[i] = (first + telem.TimeStamp(i)) * telem.SecondTS
		}
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          stamps[0],
			Keys:           channel.Keys{data.Key()},
			ControlSubject: testSubject,
		}))
		clock := w.Clocks()[data.Key()]
		Expect(w.Write(frame.NewMulti(channel.Keys{clock, data.Key()}, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(values),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return data, clock
	}

	It("Should reach a subject that may read only the output and its inputs", func(
		ctx SpecContext,
	) {
		a, aClock := task(ctx, 1, 1, 2, 3, 4)
		b, bClock := task(ctx, 1, 10, 20, 30, 40)
		Expect(aClock).ToNot(Equal(bClock))
		output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     UniqueChannelName(),
			DataType:   telem.Float64T,
			Expression: "return " + a.Handle + " + " + b.Handle,
		}))
		u := createUserGranted(ctx, svcframer.ResourceIDs(channel.Keys{
			output.Key(), a.Key(), b.Key(),
		})...)
		res := MustSucceed(apiSvc.Read(
			subjectCtx(ctx, u.ResourceID()),
			apiframer.ReadRequest{
				Keys:       channel.Keys{output.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			},
		))
		it := MustSucceed(res.OpenIterator(
			ctx,
			channel.Keys{output.Key()},
			res.TimeRanges[0],
			false,
		))
		Expect(it.SeekFirst()).To(BeTrue())
		Expect(it.Next(apiframer.IteratorAutoSpan)).To(BeTrue())
		fr := it.Value()
		Expect(it.Close()).To(Succeed())
		Expect(fr.KeysSlice()).ToNot(ContainElement(a.Key()))
		Expect(fr.KeysSlice()).ToNot(ContainElement(b.Key()))
		var (
			stamps = make([]telem.TimeStamp, 0, 4)
			values = make([]float64, 0, 4)
		)
		for _, s := range fr.Get(output.Key()).Series {
			values = append(values, s.Unmarshal[float64]()...)
		}
		for _, s := range fr.TimeOf(output.Key()).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(values).To(Equal([]float64{11, 22, 33, 44}))
		Expect(stamps).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
			4 * telem.SecondTS,
		}))
	})
})
