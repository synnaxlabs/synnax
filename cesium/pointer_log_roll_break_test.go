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
	"math/rand/v2"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer log roll breaker", func() {
	It("Should read a data channel across a roll of its clock's segment", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(1<<20),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stop := StartRun(db.Run)
		defer func() {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}()
		idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Uint8T},
		)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    2,
			Types:    types,
		}))
		// Sample i has stamp 2(i + 1) and value i mod 251. The clock's segment reaches
		// the cap of 2^20 bytes, and seals, after 2^17 samples, while the data segment
		// holds 2^17 bytes and stays open.
		const chunk = 1 << 14
		stamps := make([]telem.TimeStamp, chunk)
		values := make([]uint8, chunk)
		write := func(from, n int) {
			GinkgoHelper()
			for i := range n {
				stamps[i] = telem.TimeStamp(2 * (from + i + 1))
				values[i] = uint8((from + i) % 251)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps[:n]),
				telem.NewSeries(values[:n]),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		const roll = 1 << 17
		for from := 0; from < roll; from += chunk {
			write(from, chunk)
		}
		write(roll, 16)
		Expect(w.Close(ctx)).To(Succeed())
		// sizes returns the size of each segment file of key.
		sizes := func(key cesium.ChannelKey) []int64 {
			GinkgoHelper()
			var out []int64
			dir := strconv.FormatUint(uint64(key), 10)
			for _, e := range MustSucceed(fs.List(dir)) {
				if strings.HasSuffix(e.Name(), ".seg") {
					out = append(out, e.Size())
				}
			}
			return out
		}
		// The compactor encodes the sealed clock segment as progressions in a new file,
		// then removes the old one. Wait for the end of that rewrite, so the count does
		// not see both files.
		Eventually(func(g Gomega) {
			s := sizes(idx)
			g.Expect(s).To(HaveLen(2))
			g.Expect(s).To(HaveEach(BeNumerically("<", 1<<20)))
		}).Should(Succeed())
		Expect(sizes(data)).To(HaveLen(1))
		tr := telem.TimeRange{
			Start: telem.TimeStamp(2 * (roll - 4 + 1)),
			End:   telem.TimeStamp(2*(roll+4+1) + 1),
		}
		fr := MustSucceed(db.Read(ctx, tr, data))
		var got []uint8
		for _, s := range fr.Get(data).Series {
			got = append(got, s.Data...)
		}
		want := make([]uint8, 0, 9)
		for i := roll - 4; i <= roll+4; i++ {
			want = append(want, uint8(i%251))
		}
		Expect(got).To(Equal(want))
	})
})

var _ = Describe("Pointer log seek breaker", func() {
	DescribeTable(
		"Should seek at or before the largest stamp",
		func(ctx SpecContext, opts ...cesium.Option) {
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				append([]cesium.Option{
					cesium.WithFS(xfs.NewMem()),
					cesium.WithRandom(rand.NewPCG(1, 2)),
					cesium.WithLogFileSize(minLogFileSize),
				}, opts...)...,
			))
			stop := StartRun(db.Run)
			defer func() {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}()
			idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
			keys := []cesium.ChannelKey{idx, data}
			types := testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](10, 11),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data},
				Bounds:   telem.TimeRangeMax,
			}))
			defer func() { Expect(iter.Close()).To(Succeed()) }()
			Expect(iter.SeekLE(ctx, telem.TimeStampMax)).To(BeTrue())
		},
		Entry("old layout"),
		Entry("pointer log", cesium.WithPointerLog()),
	)
})
