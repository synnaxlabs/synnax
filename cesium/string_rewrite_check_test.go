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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: strings that a write puts back in a deleted time range",
	func() {
		var s *stringDB
		// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
		BeforeEach(func() { DeferCleanup(func() { s = nil }) })
		// value is the string of sample n with prefix, whose length changes with n.
		value := func(prefix string, n int) string {
			return strings.Repeat(prefix, n%7) + strconv.Itoa(n)
		}
		BeforeEach(func(ctx SpecContext) { s = openStringDB(ctx) })
		// write writes the samples from to to with prefix in one writer, in commits of
		// per samples.
		write := func(ctx context.Context, prefix string, from, to, per int) {
			GinkgoHelper()
			s.write(ctx, from, to, per, func(n int) (int64, string) {
				return int64(len(prefix)*1000 + n), value(prefix, n)
			})
		}

		It("Should read back exactly the strings that a write puts in a deleted part "+
			"of a stretch, and in a whole stretch that a delete emptied", func(
			ctx SpecContext,
		) {
			openIter := func() *cesium.Iterator {
				GinkgoHelper()
				return MustSucceed(s.db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: s.readKeys,
				}))
			}
			// A read that stays open across each delete and write reads the newest
			// state at each seek.
			kept := openIter()
			DeferCleanup(func() { Expect(kept.Close()).To(Succeed()) })
			reads := []func() ([]int64, []string){
				func() ([]int64, []string) { return s.read(ctx) },
				func() ([]int64, []string) {
					iter := openIter()
					defer func() { Expect(iter.Close()).To(Succeed()) }()
					return s.readIter(ctx, iter)
				},
				func() ([]int64, []string) { return s.readIter(ctx, kept) },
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
			Expect(s.db.DeleteTimeRange(ctx, s.keys, nil, (12 * telem.SecondTS).Range(
				16*telem.SecondTS,
			))).To(Succeed())
			write(ctx, "bbb", 12, 15, 3)
			for n := 12; n <= 15; n++ {
				wantNums[n-10], wantStrs[n-10] = int64(3000+n), value("bbb", n)
			}
			expectRead(wantNums, wantStrs)

			Expect(s.db.DeleteTimeRange(ctx, s.keys, nil, (10 * telem.SecondTS).Range(
				20*telem.SecondTS,
			))).To(Succeed())
			expectRead(nil, nil)
			write(ctx, "c", 10, 19, 2)
			for n := 10; n <= 19; n++ {
				wantNums[n-10], wantStrs[n-10] = int64(1000+n), value("c", n)
			}
			expectRead(wantNums, wantStrs)
		})
	})
