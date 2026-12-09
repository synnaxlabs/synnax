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
	"github.com/synnaxlabs/cesium/internal/domain"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a write that claims a stamp that another writer of its data channel wrote",
	func() {
		const index, data cesium.ChannelKey = 1, 2
		var db *cesium.DB
		BeforeEach(func(ctx SpecContext) {
			opened := openDBOnFS(ctx, xfs.NewMem())
			DeferCleanup(func() { Expect(opened.Close()).To(Succeed()) })
			db = opened
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
			c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(c.Write(ctx, telem.UnaryFrame(
				index,
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
			), nil))
			MustSucceed2(c.Commit(ctx, nil))
			Expect(c.Close()).To(Succeed())
		})
		// open opens a writer of the data channel alone that starts at second s.
		open := func(ctx SpecContext, s int) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    telem.TimeStamp(s) * telem.SecondTS,
			}))
		}
		frame := func(values ...int64) cesium.Frame {
			return telem.UnaryFrame(data, telem.NewSeriesV(values...))
		}
		// at returns the samples of the data channel that a read of the second that
		// starts at second s returns.
		at := func(ctx SpecContext, s int) []int64 {
			GinkgoHelper()
			series := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(s, s+1), data)).
				Get(data)
			out := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}

		DescribeTable("Should refuse the write, change nothing, and let the other "+
			"writer go on", func(ctx SpecContext, first, start int, values []int64) {
			d := open(ctx, first)
			MustSucceed2(d.Write(ctx, frame(int64(10*first)), nil))
			e := open(ctx, start)
			Expect(e.Write(ctx, frame(values...), nil)).
				Error().To(MatchError(domain.ErrWriteConflict))
			for s := 10; s <= 13; s++ {
				Expect(at(ctx, s)).To(BeEmpty())
			}
			MustSucceed2(d.Write(ctx, frame(int64(10*(first+1))), nil))
			MustSucceed2(d.Commit(ctx, nil))
			for s := 10; s <= 13; s++ {
				if s == first || s == first+1 {
					Expect(at(ctx, s)).To(Equal([]int64{int64(10 * s)}))
				} else {
					Expect(at(ctx, s)).To(BeEmpty())
				}
			}
			Expect(d.Close()).To(Succeed())
			Expect(e.Close()).To(MatchError(domain.ErrWriteConflict))
		},
			Entry(
				"at the stamp of the first sample of the other writer",
				10,
				10,
				[]int64{110},
			),
			Entry(
				"from a stamp before the samples of the other writer into them",
				11,
				10,
				[]int64{100, 101},
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"stamp of the index",
				11,
				10,
				[]int64{100, 101, 102, 103, 104},
			),
		)
	},
)
