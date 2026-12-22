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

// The time of a calculation of several inputs is its own, so it tells nothing about an
// index that a subject may not read.
var _ = Describe("Check: the time of a calculation of several inputs", func() {
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.Name = UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// task creates a channel with an index of its own, and writes values to it from
	// the second first on.
	task := func(
		ctx SpecContext,
		first telem.TimeStamp,
		values ...float64,
	) (index, data channel.Channel) {
		GinkgoHelper()
		index = create(ctx, channel.Channel{DataType: telem.TimestampT, IsIndex: true})
		data = create(ctx, channel.Channel{
			DataType: telem.Float64T, LocalIndex: index.LocalKey,
		})
		stamps := make([]telem.TimeStamp, len(values))
		for i := range stamps {
			stamps[i] = (first + telem.TimeStamp(i)) * telem.SecondTS
		}
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start: stamps[0], Keys: keys, ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(values),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return index, data
	}

	DescribeTable("Should reach a subject that may read the output and its inputs, "+
		"and not their indexes",
		func(ctx SpecContext, timestampsIncluded bool) {
			aIndex, a := task(ctx, 1, 1, 2, 3, 4)
			bIndex, b := task(ctx, 1, 10, 20, 30, 40)
			output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: "return " + a.Name + " + " + b.Name,
			}))
			u := createUserGranted(ctx, svcframer.ResourceIDs(channel.Keys{
				output.Key(), a.Key(), b.Key(),
			})...)
			res := MustSucceed(apiSvc.Read(
				subjectCtx(ctx, u.ResourceID()),
				apiframer.ReadRequest{
					Keys:               channel.Keys{output.Key()},
					TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
					TimestampsIncluded: timestampsIncluded,
				},
			))
			Expect(res.UntimedKeys).To(BeEmpty())
			it := MustSucceed(res.OpenIterator(
				ctx,
				channel.Keys{output.Key()},
				res.TimeRanges[0],
				res.UntimedKeys,
				false,
			))
			Expect(it.SeekFirst()).To(BeTrue())
			Expect(it.Next(apiframer.IteratorAutoSpan)).To(BeTrue())
			fr := it.Value()
			Expect(it.Close()).To(Succeed())
			var (
				stamps []telem.TimeStamp
				values []float64
			)
			for key, s := range fr.Entries() {
				Expect(key).ToNot(BeElementOf(
					aIndex.Key(), bIndex.Key(), a.Key(), b.Key(),
				))
				if key == output.Key() {
					Expect(s.Clock).ToNot(BeElementOf(
						uint32(aIndex.Key()), uint32(bIndex.Key()),
					))
					values = append(values, s.Unmarshal[float64]()...)
				} else {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(values).To(Equal([]float64{11, 22, 33, 44}))
			Expect(stamps).To(Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
				4 * telem.SecondTS,
			}))
		},
		Entry("in a read of samples", false),
		Entry("in a read that includes timestamps", true),
	)
})
