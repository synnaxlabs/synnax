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
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: strings that a write puts back in a deleted time range",
	func() {
		var (
			db             *cesium.DB
			idx, num, str  cesium.ChannelKey
			keys, readKeys []cesium.ChannelKey
		)
		BeforeEach(func() {
			DeferCleanup(func() { db = nil })
		})
		// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
		BeforeEach(func() { DeferCleanup(func() { db = nil }) })
		// value is the string of sample n with prefix, whose length changes with n.
		value := func(prefix string, n int) string {
			return strings.Repeat(prefix, n%7) + strconv.Itoa(n)
		}
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
			idx, num = GenerateChannelKey(), GenerateChannelKey()
			str = GenerateChannelKey()
			keys = []cesium.ChannelKey{idx, num, str}
			readKeys = []cesium.ChannelKey{num, str}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: num, Index: idx, DataType: telem.Int64T},
				cesium.Channel{Key: str, Index: idx, DataType: telem.StringT},
			)).To(Succeed())
		})
		// write writes the samples from to to with prefix in one writer, in commits of
		// per samples.
		write := func(ctx context.Context, prefix string, from, to, per int) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    telem.TimeStamp(from) * telem.SecondTS,
			}))
			for start := from; start <= to; start += per {
				var (
					stamps []telem.TimeStamp
					nums   []int64
					strs   []string
				)
				for n := start; n < start+per && n <= to; n++ {
					stamps = append(stamps, telem.TimeStamp(n))
					nums = append(nums, int64(len(prefix)*1000+n))
					strs = append(strs, value(prefix, n))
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

		It("Should read back exactly the strings that a write puts in a deleted part "+
			"of a stretch, and in a whole stretch that a delete emptied", func(
			ctx SpecContext,
		) {
			readIter := func(iter *cesium.Iterator) ([]int64, []string) {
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
			openIter := func() *cesium.Iterator {
				GinkgoHelper()
				return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: readKeys,
				}))
			}
			reads := []func() ([]int64, []string){
				func() ([]int64, []string) {
					return samples(MustSucceed(db.Read(
						ctx,
						telem.TimeRangeMax,
						readKeys...,
					)))
				},
				func() ([]int64, []string) {
					iter := openIter()
					defer func() { Expect(iter.Close()).To(Succeed()) }()
					return readIter(iter)
				},
			}
			wantNums := make([]int64, 0, 10)
			wantStrs := make([]string, 0, 10)
			expectRead := func(nums []int64, strs []string) {
				GinkgoHelper()
				for i, rd := range reads {
					gotNums, gotStrs := rd()
					if len(nums) == 0 {
						Expect(gotNums).To(BeEmpty())
						Expect(gotStrs).To(BeEmpty())
						continue
					}
					Expect(gotNums).To(Equal(nums), "read %d", i)
					Expect(gotStrs).To(Equal(strs), "read %d", i)
				}
			}
			write(ctx, "a", 10, 19, 4)
			for n := 10; n <= 19; n++ {
				wantNums = append(wantNums, int64(1000+n))
				wantStrs = append(wantStrs, value("a", n))
			}
			expectRead(wantNums, wantStrs)
			// A delete that cuts the stamps of the clock of an open read freezes the
			// read: it keeps the samples of its last load until it closes.
			held := openIter()
			DeferCleanup(func() { Expect(held.Close()).To(Succeed()) })
			first := slices.Clone(wantNums)
			firstStrs := slices.Clone(wantStrs)
			expectHeld := func() {
				GinkgoHelper()
				nums, strs := readIter(held)
				Expect(nums).To(Equal(first))
				Expect(strs).To(Equal(firstStrs))
			}
			expectHeld()

			Expect(db.DeleteTimeRange(ctx, keys, (12 * telem.SecondTS).Range(
				16*telem.SecondTS,
			))).To(Succeed())
			write(ctx, "bbb", 12, 15, 3)
			for n := 12; n <= 15; n++ {
				wantNums[n-10], wantStrs[n-10] = int64(3000+n), value("bbb", n)
			}
			expectRead(wantNums, wantStrs)
			expectHeld()

			Expect(db.DeleteTimeRange(ctx, keys, (10 * telem.SecondTS).Range(
				20*telem.SecondTS,
			))).To(Succeed())
			expectRead(nil, nil)
			expectHeld()
			write(ctx, "c", 10, 19, 2)
			for n := 10; n <= 19; n++ {
				wantNums[n-10], wantStrs[n-10] = int64(1000+n), value("c", n)
			}
			expectRead(wantNums, wantStrs)
			expectHeld()
		})
	})
