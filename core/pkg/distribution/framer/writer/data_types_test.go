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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data types", func() {
	var (
		db        *testDB
		other, ch channel.Key
		openWith  = func(ctx SpecContext, cfg writer.Config) (*writer.Writer, error) {
			cfg.ControlSubject = testSubject
			if cfg.Start == 0 {
				cfg.Start = 10 * telem.SecondTS
			}
			cfg.EnableAutoCommit = new(false)
			cfg.Sync = new(true)
			return db.svc.Open(context.WithoutCancel(ctx), cfg)
		}
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		other = channel.Key(db.createStored(ctx, telem.Int64T))
		ch = channel.Key(db.createStored(ctx, telem.Float64T))
	})

	DescribeTable("Should fail an open whose data types do not fit its channels", func(
		ctx SpecContext,
		cfg func() writer.Config,
		msg string,
	) {
		Expect(openWith(ctx, cfg())).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("data_types: ")),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry("a type for a channel the writer does not open", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{other},
				DataTypes: map[channel.Key]telem.DataType{ch: telem.Float32T},
			}
		}, "has a data type, but the writer does not open it"),
		Entry("an empty type", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{other, ch},
				DataTypes: map[channel.Key]telem.DataType{ch: ""},
			}
		}, "has an empty data type"),
		Entry("an unknown type", func() writer.Config {
			return writer.Config{
				Keys:      channel.Keys{other, ch},
				DataTypes: map[channel.Key]telem.DataType{ch: "float"},
			}
		}, `has an unknown data type "float"`),
	)

	DescribeTable("Should write a stored channel in the type that the writer names, "+
		"beside its segments of the declared type", func(
		ctx SpecContext,
		values telem.Series,
	) {
		write := func(cfg writer.Config, values telem.Series, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			cfg.Keys = channel.Keys{ch}
			cfg.Start = seconds[0] * telem.SecondTS
			w := MustSucceed(openWith(ctx, cfg))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[ch], ch},
				[]telem.Series{telem.NewSeriesSecondsTSV(seconds...), values},
			))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
		}
		write(writer.Config{}, telem.NewSeriesV(1.5, 2.5), 10, 11)
		write(writer.Config{
			DataTypes: map[channel.Key]telem.DataType{ch: values.DataType},
		}, values, 20, 21)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(ch)))
		series := fr.Get(cesium.ChannelKey(ch)).Series
		Expect(series).To(HaveLen(2))
		Expect(series[0].DataType).To(Equal(telem.Float64T))
		Expect(series[0].Data).To(Equal(telem.NewSeriesV(1.5, 2.5).Data))
		Expect(series[1].DataType).To(Equal(values.DataType))
		Expect(series[1].Data).To(Equal(values.Data))
	},
		Entry("string", telem.NewSeriesV("a", "bb")),
		Entry("video", telem.Series{
			DataType: telem.VideoT,
			Data: telem.NewSeriesV(
				telem.EncodeVideoSample(telem.VideoSample{
					Codec: telem.VideoCodecH264, Keyframe: true, Data: []byte{1, 2},
				}),
				telem.EncodeVideoSample(telem.VideoSample{
					Codec: telem.VideoCodecH264, Data: []byte{3},
				}),
			).Data,
		}),
	)
})
