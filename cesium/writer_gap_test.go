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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer writes after another holder wrote the domain", func() {
	var (
		db           *cesium.DB
		idx, d, y, z cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func() {
		idx, d = GenerateChannelKey(), GenerateChannelKey()
		y, z = GenerateChannelKey(), GenerateChannelKey()
	})
	create := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: d, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: y, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: z, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	}
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
		autoCommit bool,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:         keys,
			Clock:            idx,
			Start:            start,
			EnableAutoCommit: new(autoCommit),
		}))
	}
	values := func(
		ctx SpecContext,
		key cesium.ChannelKey,
		tr telem.TimeRange,
	) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
		out := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	// between returns the values of key in [from, to), in seconds.
	between := func(
		ctx SpecContext,
		key cesium.ChannelKey,
		from, to int,
	) []int64 {
		GinkgoHelper()
		return values(ctx, key, telem.NewRangeSeconds(from, to))
	}
	// yz returns a frame of y and z, with the same values in each.
	yz := func(vals ...int64) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{y, z},
			[]telem.Series{telem.NewSeriesV(vals...), telem.NewSeriesV(vals...)},
		)
	}
	skipZ := func(k cesium.ChannelKey) bool { return k == z }
	closeWriters := func(ctx context.Context, ws ...*cesium.Writer) {
		GinkgoHelper()
		for _, w := range ws {
			Expect(w.Close(ctx)).To(Succeed())
		}
	}

	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should start the new domain of a later data series of a frame at the "+
					"stamp of the write after a write that skipped it",
				func(ctx SpecContext, stamps []telem.TimeStamp) {
					db = mustOpenDBOnFS(ctx, openFS())
					create(ctx)
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
					))).To(Succeed())
					w := open(ctx, 10*telem.SecondTS, false, y, z)
					mustWrite(ctx, w, yz(1, 2))
					_, skipped := MustSucceed2(w.Write(ctx, yz(3), skipZ))
					Expect(skipped).To(BeTrue())
					mustWrite(ctx, w, yz(4))
					Expect(mustCommit(ctx, w)).To(Equal(13*telem.SecondTS + 1))
					closeWriters(ctx, w)
					Expect(between(ctx, y, 10, 14)).To(Equal([]int64{1, 2, 3, 4}))
					Expect(between(ctx, z, 10, 13)).To(Equal([]int64{1, 2}))
					Expect(between(ctx, z, 13, 14)).To(Equal([]int64{4}))
				},
				Entry(
					"when the index ends at the write",
					[]telem.TimeStamp{10, 11, 12, 13},
				),
				Entry(
					"when the index stamps a later sample",
					[]telem.TimeStamp{10, 11, 12, 13, 14},
				),
			)
			DescribeTable(
				"Should start the domain of a data series that the first writes of a "+
					"frame skipped at the stamp of its own first write",
				func(ctx SpecContext, skips int) {
					db = mustOpenDBOnFS(ctx, openFS())
					create(ctx)
					stamps := make([]telem.TimeStamp, skips+1)
					for i := range stamps {
						stamps[i] = telem.TimeStamp(10 + i)
					}
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(stamps...),
					))).To(Succeed())
					w := open(ctx, 10*telem.SecondTS, false, y, z)
					for i := range skips {
						_, skipped := MustSucceed2(w.Write(ctx, yz(int64(i+1)), skipZ))
						Expect(skipped).To(BeTrue())
					}
					mustWrite(ctx, w, yz(int64(skips+1)))
					first := 10 + skips
					Expect(mustCommit(ctx, w)).
						To(Equal(telem.TimeStamp(first)*telem.SecondTS + 1))
					closeWriters(ctx, w)
					all := make([]int64, skips+1)
					for i := range all {
						all[i] = int64(i + 1)
					}
					Expect(between(ctx, y, 10, first+1)).To(Equal(all))
					Expect(between(ctx, z, 10, first)).To(BeEmpty())
					Expect(between(ctx, z, first, first+1)).
						To(Equal([]int64{int64(skips + 1)}))
				},
				Entry("after one write that skipped it", 1),
				Entry("after two writes that skipped it", 2),
			)
		})
	}
})
