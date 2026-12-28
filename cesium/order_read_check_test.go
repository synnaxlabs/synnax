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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: reads of the pointer log while writers add, extend, and "+
	"seal", func() {
	var s *stringDB
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { s = nil }) })
	// value is the string of sample n, whose length changes with n.
	value := func(n int) string { return strings.Repeat("x", n%7) + strconv.Itoa(n) }
	BeforeEach(func(ctx SpecContext) { s = openStringDB(ctx) })
	// write writes the samples from to to in one writer, in commits of five samples.
	write := func(ctx context.Context, from, to int) {
		GinkgoHelper()
		s.write(ctx, from, to, 5, func(n int) (int64, string) {
			return int64(n), value(n)
		})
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
						iter := MustSucceed(s.db.OpenIterator(cesium.IteratorConfig{
							Bounds:        telem.TimeRangeMax,
							Channels:      s.readKeys,
							AutoChunkSize: 3,
						}))
						check(s.readIter(ctx, iter))
						Expect(iter.Close()).To(Succeed())
					} else {
						check(s.read(ctx))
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
		nums, strs := s.read(ctx)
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
