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
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: reads of the pointer log while writers add, extend, and "+
	"seal", func() {
	var (
		db             *cesium.DB
		idx, num, str  cesium.ChannelKey
		keys, readKeys []cesium.ChannelKey
		types          map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	// value is the string of sample n, whose length changes with n.
	value := func(n int) string { return strings.Repeat("x", n%7) + strconv.Itoa(n) }
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, num, str = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, num, str}
		readKeys = []cesium.ChannelKey{num, str}
		types = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: num, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: str, Index: idx, DataType: telem.StringT},
		)
	})
	// write writes the samples from to to in one writer, in commits of five samples.
	write := func(ctx context.Context, from, to int) {
		GinkgoHelper()
		const per = 5
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.TimeStamp(from) * telem.SecondTS,
			Types:    types,
		}))
		for start := from; start <= to; start += per {
			var (
				stamps []telem.TimeStamp
				nums   []int64
				strs   []string
			)
			for n := start; n < start+per && n <= to; n++ {
				stamps = append(stamps, telem.TimeStamp(n))
				nums = append(nums, int64(n))
				strs = append(strs, value(n))
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeries(nums),
				telem.NewSeries(strs),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	// samples returns the numbers and the strings of a frame of num and str.
	samples := func(fr cesium.Frame) ([]int64, []string) {
		nums := make([]int64, 0, fr.Get(num).Len())
		strs := make([]string, 0, fr.Get(str).Len())
		for _, s := range fr.Get(num).Series {
			nums = append(nums, s.Unmarshal[int64]()...)
		}
		for _, s := range fr.Get(str).Series {
			for j := range int(s.Len()) {
				strs = append(strs, string(s.At(j)))
			}
		}
		return nums, strs
	}
	// readAll reads the numbers and the strings of iter from its first sample to its
	// last.
	readAll := func(ctx context.Context, iter *cesium.Iterator) ([]int64, []string) {
		var (
			nums []int64
			strs []string
		)
		for ok := iter.SeekFirst(ctx); ok; ok = iter.Next(ctx, cesium.AutoSpan) {
			ns, ss := samples(iter.Value())
			nums, strs = append(nums, ns...), append(strs, ss...)
		}
		return nums, strs
	}

	It("Should read each sample with its own string, in time order, from iterators "+
		"and reads that run while writers add stretches before and after the "+
		"others, extend them, and seal their segments", func(ctx SpecContext) {
		// Each stretch k holds the samples from 100k+1 to 100k+20, and the order puts
		// stretches before stretches that the writers already wrote.
		order := []int{5, 2, 7, 0, 9, 3, 6, 1, 8, 4}
		// check fails a read whose samples are out of time order, outside every
		// stretch, or with a string of another sample. A read loads each key at its own
		// time, and a commit publishes its keys one at a time, so check reads each key
		// apart.
		check := func(nums []int64, strs []string) {
			GinkgoHelper()
			stretch := func(n, prev int64, i int) {
				GinkgoHelper()
				Expect(n % 100).To(BeNumerically(">=", 1))
				Expect(n % 100).To(BeNumerically("<=", 20))
				if i > 0 {
					Expect(n).To(BeNumerically(">", prev))
				}
			}
			for i, n := range nums {
				stretch(n, nums[max(i-1, 0)], i)
			}
			var prev int64
			for i, v := range strs {
				n := int64(MustSucceed(strconv.Atoi(strings.TrimLeft(v, "x"))))
				Expect(v).To(Equal(value(int(n))))
				stretch(n, prev, i)
				prev = n
			}
		}
		var (
			done    = make(chan struct{})
			readers sync.WaitGroup
		)
		for r := range 4 {
			readers.Go(func() {
				defer GinkgoRecover()
				for n := 0; ; n++ {
					if (r+n)%2 == 0 {
						iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.TimeRangeMax,
							Channels:      readKeys,
							AutoChunkSize: 3,
						}))
						check(readAll(ctx, iter))
						Expect(iter.Close()).To(Succeed())
					} else {
						check(samples(MustSucceed(db.Read(
							ctx,
							telem.TimeRangeMax,
							readKeys...,
						))))
					}
					select {
					case <-done:
						return
					default:
					}
				}
			})
		}
		for _, k := range order {
			write(ctx, 100*k+1, 100*k+20)
		}
		close(done)
		readers.Wait()
		nums, strs := samples(
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, readKeys...)),
		)
		var want []int64
		for k := range 10 {
			for n := 100*k + 1; n <= 100*k+20; n++ {
				want = append(want, int64(n))
			}
		}
		Expect(nums).To(Equal(want))
		Expect(strs).To(HaveLen(len(want)))
		check(nums, strs)
	})
})
