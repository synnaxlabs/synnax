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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer groups", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
	)
	open := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
		index, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, index, data, telem.Int64T)
	}
	BeforeEach(func(ctx SpecContext) {
		DeferCleanup(func() { db = nil })
		open(ctx, cesium.WithPointerLog())
	})
	group := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Groups: []cesium.Group{{Index: index, Keys: keys}},
			Start:  10 * telem.SecondTS,
		}
	}
	read := func(ctx SpecContext, key cesium.ChannelKey) []byte {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Data()
	}

	It("Should write the keys of a group on its index", func(ctx SpecContext) {
		cfg := group(data, index, data)
		other := cesium.WriterConfig{
			Groups: []cesium.Group{{Index: data, Keys: []cesium.ChannelKey{data}}},
		}
		w := MustSucceed(db.OpenWriter(ctx, other, cfg))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{data, index},
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesSecondsTSV(10, 11),
			},
		))
		end, _ := MustSucceed2(w.Commit(ctx, nil))
		Expect(end).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, index)).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		Expect(cfg).To(Equal(group(data, index, data)))
	})

	It("Should use the stored stamps of an index that is not in the keys, until a "+
		"write includes the index", func(ctx SpecContext) {
		clock := MustSucceed(db.OpenWriter(ctx, group(index)))
		mustWrite(ctx, clock, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(clock.Commit(ctx, nil))
		syncs := 0
		cfg := group(data)
		cfg.SyncClock = func(ctx context.Context) error {
			syncs++
			return clock.Sync(ctx)
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV[int64](1)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(syncs).To(Equal(1))
		Expect(clock.Close(ctx)).To(Succeed())
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{index, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11),
				telem.NewSeriesV[int64](2),
			},
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, index)).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
	})

	It("Should hand the keys of a group to a writer of the same group", func(
		ctx SpecContext,
	) {
		write := func(w *cesium.Writer, second telem.TimeStamp, value int64) {
			GinkgoHelper()
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(value),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
		}
		from := MustSucceed(db.OpenWriter(ctx, group(index, data)))
		write(from, 10, 1)
		cfg := group(index, data)
		cfg.Start = 10*telem.SecondTS + 1
		cfg.Inheriting = true
		to := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(db.Handoff(ctx, from, to)).To(Succeed())
		Expect(from.Close(ctx)).To(Succeed())
		write(to, 11, 2)
		Expect(to.Close(ctx)).To(Succeed())
		Expect(read(ctx, index)).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
	})

	It("Should refuse a group with neither its index in the keys nor a start", func(
		ctx SpecContext,
	) {
		cfg := group(data)
		cfg.Start = 0
		Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("index not written")),
		))
	})

	It("Should refuse a group on the old layout", func(ctx SpecContext) {
		open(ctx)
		Expect(db.OpenWriter(ctx, group(index, data))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError("groups: groups require the pointer log"),
		))
	})

	DescribeTable("Should refuse an invalid group",
		func(
			ctx SpecContext,
			change func(cfg *cesium.WriterConfig),
			message string,
		) {
			cfg := group(index, data)
			change(&cfg)
			Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(message),
			))
		},
		Entry("beside a clock",
			func(cfg *cesium.WriterConfig) { cfg.Clock = index },
			"groups: cannot set clock or channels with groups",
		),
		Entry("beside channels",
			func(cfg *cesium.WriterConfig) {
				cfg.Channels = []cesium.ChannelKey{data}
			},
			"groups: cannot set clock or channels with groups",
		),
		Entry("with no index",
			func(cfg *cesium.WriterConfig) { cfg.Groups[0].Index = 0 },
			"groups.index: must be set",
		),
		Entry("with no keys",
			func(cfg *cesium.WriterConfig) { cfg.Groups[0].Keys = nil },
			"groups.keys: must be non-empty",
		),
		Entry("beside another group",
			func(cfg *cesium.WriterConfig) {
				cfg.Groups = append(cfg.Groups, cfg.Groups[0])
			},
			"groups: expected one group",
		),
	)
})
