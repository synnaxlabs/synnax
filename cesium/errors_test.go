// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ErrorProvider", func() {
	codec := errors.NewCodec(cesium.ErrorProvider(), validate.ErrorProvider())
	DescribeTable("Should encode a write that overlaps stored data as an overlap, and "+
		"decode it back", func(ctx SpecContext, opts ...cesium.Option) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		const index cesium.ChannelKey = 1
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		cfg := cesium.WriterConfig{
			Channels: []cesium.ChannelKey{index},
			Clock:    index,
			Start:    10 * telem.SecondTS,
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{index},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		_, err := db.OpenWriter(ctx, cfg)
		Expect(err).To(MatchError(validate.ErrValidation))
		pld := codec.Encode(err, false)
		Expect(pld.Type).To(Equal("sy.validation.overlap"))
		Expect(pld.Data).To(ContainSubstring("overlaps with existing data"))
		decoded := codec.Decode(pld)
		Expect(decoded).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(pld.Data),
		))
		Expect(codec.Encode(decoded, false)).To(Equal(pld))
	},
		Entry("on the domain layout"),
		Entry("on the pointer log", cesium.WithPointerLog()),
	)
	It("Should encode samples that a writer dropped as unstamped, and decode them "+
		"back", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		const index, data cesium.ChannelKey = 1, 2
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Float64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Index: index, Keys: []cesium.ChannelKey{data}}},
			Start:  10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(data, telem.NewSeriesV[float64](1, 2, 3)),
			nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		err := w.Close(ctx)
		Expect(err).To(MatchError(cesium.ErrSamplesDropped))
		pld := codec.Encode(err, false)
		Expect(pld.Type).To(Equal("sy.validation.unstamped"))
		Expect(pld.Data).To(ContainSubstring("count 3"))
		decoded := codec.Decode(pld)
		Expect(decoded).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(validate.ErrValidation),
			MatchError(pld.Data),
		))
		Expect(codec.Encode(decoded, false)).To(Equal(pld))
	})
	It("Should leave other validation errors to the validation provider", func() {
		pld := codec.Encode(validate.Errorf("bad"), false)
		Expect(pld).To(Equal(errors.Payload{Type: "sy.validation", Data: "bad"}))
		Expect(codec.Encode(codec.Decode(pld), false)).To(Equal(pld))
	})
})
