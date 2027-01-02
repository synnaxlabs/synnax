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
	"bytes"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Stored segments of mixed data types", func() {
	var ch svcchannel.Channel
	// writeAs commits series to ch at timestamps, in the type of series.
	writeAs := func(ctx SpecContext, timestamps, series telem.Series) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          timestamps.ValueAt[telem.TimeStamp](0),
			Keys:           svcchannel.Keys{ch.Key()},
			ControlSubject: testSubject,
			DataTypes: map[svcchannel.Key]telem.DataType{
				ch.Key(): series.DataType,
			},
		}))
		Expect(w.Write(frame.NewMulti(
			svcchannel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{timestamps, series},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		ch = createChannels(ctx, telem.Float32T)[0]
		writeAs(
			ctx,
			telem.NewSeriesSecondsTSV(1, 2),
			telem.NewSeriesV[float32](1.5, 2.5),
		)
		writeAs(ctx, telem.NewSeriesSecondsTSV(3, 4), telem.NewSeriesV("a", "bb"))
	})

	It("Should encode each series of a frame read in its stored type", func(
		ctx SpecContext,
	) {
		data, terminator := splitRecords(
			MustSucceed(encode(ctx, frameEncoder, read(ctx, ch))),
		)
		Expect(terminator).To(BeEmpty())
		c := codec.NewStatic(
			svcchannel.Keys{ch.Key()},
			[]telem.DataType{telem.Float32T},
		)
		series := make([]telem.Series, 0, 2)
		for _, d := range data {
			series = append(series, MustSucceed(c.Decode(d)).Get(ch.Key()).Series...)
		}
		Expect(series).To(HaveLen(2))
		Expect(series[0].DataType).To(Equal(telem.Float32T))
		Expect(series[0].Data).To(Equal(telem.NewSeriesV[float32](1.5, 2.5).Data))
		Expect(series[1].DataType).To(Equal(telem.StringT))
		Expect(series[1].Data).To(Equal(telem.NewSeriesV("a", "bb").Data))
	})

	DescribeTable(
		"Should refuse a CSV or TDMS read of stored video before the first byte",
		func(ctx SpecContext, encoder http.Encoder) {
			frame := telem.EncodeVideoSample(telem.VideoSample{
				Codec: telem.VideoCodecH264, Keyframe: true, Data: []byte{1},
			})
			writeAs(ctx, telem.NewSeriesSecondsTSV(5), telem.Series{
				DataType: telem.VideoT,
				Data:     telem.NewSeriesV(frame).Data,
			})
			var buf bytes.Buffer
			Expect(encoder.EncodeStream(ctx, &buf, read(ctx, ch))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("cannot hold video: remove channel "+ch.Handle),
				),
			))
			Expect(buf.Len()).To(BeZero())
		},
		Entry("CSV", csvEncoder),
		Entry("TDMS", tdmsEncoder),
	)

	It("Should write each CSV cell in the type of its stored segment", func(
		ctx SpecContext,
	) {
		Expect(csvRows(MustSucceed(
			encode(ctx, csvEncoder, read(ctx, ch)),
		))).To(Equal([]string{
			"1000000000,1.5",
			"2000000000,2.5",
			"3000000000,a",
			"4000000000,bb",
		}))
	})

	It("Should write the samples of each stored type to a TDMS column of that type",
		func(ctx SpecContext) {
			segments := parseTDMS(MustSucceed(
				encode(ctx, tdmsEncoder, read(ctx, ch)),
			))
			nan := telem.ByteOrder.AppendUint32(nil, 0x7FC00000)
			declaredPath := tdmsPath(tdmsTime, ch.Handle)
			Expect(tdmsChannelData(segments, declaredPath)).To(Equal(tdmsObject{
				path:     declaredPath,
				dataType: 0x09,
				count:    4,
				data: slices.Concat(
					telem.NewSeriesV[float32](1.5, 2.5).Data,
					nan,
					nan,
				),
			}))
			typed := ch.Handle + " (string)"
			var text []string
			for _, seg := range segments {
				for _, o := range seg.objects {
					if o.path == tdmsPath(typed, typed) && o.count > 0 {
						text = append(text, tdmsStrings(o)...)
					}
				}
			}
			Expect(text).To(Equal([]string{"a", "bb"}))
			Expect(decodeTDMSTimeStamps(tdmsChannelData(
				segments,
				tdmsPath(typed, tdmsTime),
			))).To(Equal([]telem.TimeStamp{3 * telem.SecondTS, 4 * telem.SecondTS}))
		},
	)
})
