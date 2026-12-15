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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the samples of a writer of the data alone after a commit "+
	"leaves the data channel that it holds", func() {
	DescribeTable(
		"Should store the later samples of the writer of the data alone only at a "+
			"commit that reaches them, at their stamps",
		func(ctx SpecContext, commit bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			index, data := GenerateChannelKey(), GenerateChannelKey()
			createWithIndex(ctx, db, index, data, telem.Int64T)
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			clock := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{index, data},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    index,
				Start:    10 * telem.SecondTS,
			}))
			clockFrame := func(s telem.TimeStamp) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{index, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(s),
						telem.NewSeriesV(int64(s)),
					},
				)
			}
			valuesFrame := func(v int64) cesium.Frame {
				return telem.UnaryFrame(data, telem.NewSeriesV(v))
			}
			// at returns the samples of the data channel in the second from s.
			at := func(s int) []int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(s, s+1), data))
				out := make([]int64, 0, fr.Get(data).Len())
				for _, series := range fr.Get(data).Series {
					out = append(out, series.Unmarshal[int64]()...)
				}
				return out
			}
			MustSucceed2(clock.Write(ctx, clockFrame(10), nil))
			MustSucceed2(values.Write(ctx, valuesFrame(110), nil))
			_, skipped := MustSucceed2(clock.Write(ctx, clockFrame(11), skipData))
			Expect(skipped).To(BeTrue())
			MustSucceed2(clock.Commit(ctx, skipData))
			end, refused := MustSucceed2(values.Commit(ctx, nil))
			Expect(end).ToNot(BeZero())
			Expect(refused).To(BeFalse())
			MustSucceed2(values.Write(ctx, valuesFrame(120), nil))
			_, skipped = MustSucceed2(clock.Write(ctx, clockFrame(12), skipData))
			Expect(skipped).To(BeTrue())
			end, refused = MustSucceed2(clock.Commit(ctx, skipData))
			Expect(refused).To(BeFalse())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			Expect(at(12)).To(BeEmpty())
			if commit {
				_, refused = MustSucceed2(values.Commit(ctx, nil))
				Expect(refused).To(BeFalse())
				Expect(at(12)).To(Equal([]int64{120}))
			}
			Expect(values.Close(ctx)).To(Succeed())
			if !commit {
				Expect(at(12)).To(BeEmpty())
			}
			MustSucceed2(clock.Write(ctx, clockFrame(13), nil))
			Expect(
				MustSucceed2(clock.Commit(ctx, nil)),
			).To(Equal(13*telem.SecondTS + 1))
			Expect([][]int64{at(10), at(11), at(12), at(13)}).To(Equal(
				[][]int64{{10}, {110}, {120}, {13}},
			))
		},
		Entry("when the writer of the data alone commits its later sample", true),
		Entry("when the writer of the data alone closes with no commit", false),
	)
})
