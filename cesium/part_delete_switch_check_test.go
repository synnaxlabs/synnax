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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// partSwitchClock is a clock of its own whose key comes after each other key of a
// partLoadRun, so that a load for a delete of several keys reads its Channel last.
const partSwitchClock cesium.ChannelKey = 9

// partSwitchCommit commits a sample at each second of tr to the index clock and to
// each float64 channel of data, whose samples are their own second.
func partSwitchCommit(
	ctx context.Context,
	db *cesium.DB,
	tr telem.TimeRange,
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) {
	GinkgoHelper()
	var (
		stamps []telem.TimeStamp
		values []float64
	)
	for t := tr.Start; t < tr.End; t += telem.SecondTS {
		stamps = append(stamps, t)
		values = append(values, float64(t/telem.SecondTS))
	}
	keys := append([]cesium.ChannelKey{clock}, data...)
	series := make([]telem.Series, 0, len(keys))
	series = append(series, telem.NewSeries(stamps))
	chs := make([]testutil.Channel, 0, len(keys))
	chs = append(chs, testutil.Channel{
		Key: clock, IsIndex: true, DataType: telem.TimestampT,
	})
	for _, key := range data {
		series = append(series, telem.NewSeries(values))
		chs = append(chs, testutil.Channel{
			Key: key, Index: clock, DataType: telem.Float64T,
		})
	}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    clock,
		Start:    tr.Start,
		Types:    testutil.Types(chs...),
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// partSwitchSeconds returns the stored stamps of clock in seconds.
func partSwitchSeconds(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
) []int {
	GinkgoHelper()
	out := []int{}
	for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
		Get(clock).Series {
		for _, t := range s.Unmarshal[telem.TimeStamp]() {
			out = append(out, int(t/telem.SecondTS))
		}
	}
	return out
}

func partSwitchSpan(start, end int) []int {
	out := make([]int, 0, end-start)
	for s := start; s < end; s++ {
		out = append(out, s)
	}
	return out
}

var _ = Describe("Check: a delete over parted segments that a switch meets", func() {
	DescribeTable("Should delete from a clock whose first part comes while the delete "+
		"loads the records of another key",
		func(ctx SpecContext, at, switches int, emptied bool) {
			r := newPartLoadRun(ctx, 1)
			partSwitchCommit(
				ctx, r.db, partLoadSpan(100, 20), partDelIndex, partDelData,
			)
			r.switchHead(ctx)
			r.switchHead(ctx)
			// The part cache of the new process holds no record.
			r.reopen(ctx)
			partSwitchCommit(ctx, r.db, partLoadSpan(100, 20), partSwitchClock)

			landed := false
			first := []cesium.ChannelKey{partDelIndex, partDelData}
			r.hook.set(at, func() {
				defer GinkgoRecover()
				landed = true
				if emptied {
					// The next switch drops the part, so the first part of the clock
					// is the only part of the head.
					Expect(
						r.db.DeleteTimeRange(ctx, first, nil, partLoadSpan(0, 1000)),
					).
						To(Succeed())
				}
				for range switches {
					r.switchHead(ctx)
				}
				r.barrier(ctx)
			}, nil)
			Expect(r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{partDelIndex, partDelData, partSwitchClock},
				nil,
				partLoadSpan(105, 10),
			)).To(Succeed())
			r.hook.set(0, nil, nil)
			Expect(landed).To(BeTrue(), "the switches land in the load of the delete")

			kept := append(partSwitchSpan(100, 105), partSwitchSpan(115, 120)...)
			other := kept
			if emptied {
				other = []int{}
			}
			expectKept := func() {
				GinkgoHelper()
				Expect(partSwitchSeconds(ctx, r.db, partSwitchClock)).To(Equal(kept))
				Expect(partSwitchSeconds(ctx, r.db, partDelIndex)).To(Equal(other))
			}
			expectKept()
			r.reopen(ctx)
			expectKept()
			r.switchHead(ctx)
			r.switchHead(ctx)
			r.reopen(ctx)
			expectKept()
			r.close(ctx)
		},
		func(at, switches int, emptied bool) string {
			return fmt.Sprintf(
				"part call %d, %d switches, other key emptied: %t",
				at, switches, emptied,
			)
		},
		Entry(nil, 0, 1, true),
		Entry(nil, 0, 2, true),
		Entry(nil, 1, 1, true),
		Entry(nil, 0, 1, false),
		Entry(nil, 1, 1, false),
		Entry(nil, 1, 2, false),
	)

	DescribeTable("Should remove a clock and its many data channels when a switch "+
		"meets the search for the users of the clock, and let their keys start again",
		func(ctx SpecContext, at, switches int, fresh bool) {
			const channels = 40
			r := newPartLoadRun(ctx, 1)
			keys := make([]cesium.ChannelKey, 0, 1+channels)
			keys = append(keys, partSwitchClock)
			for i := range cesium.ChannelKey(channels) {
				keys = append(keys, 100+i)
			}
			// Each part holds records of the clock and of a quarter of the channels.
			for i := range 4 {
				data := keys[1+i*channels/4 : 1+(i+1)*channels/4]
				partSwitchCommit(
					ctx, r.db, partLoadSpan(100+20*i, 10), partSwitchClock, data...,
				)
				r.switchHead(ctx)
			}
			r.switchHead(ctx)
			parts := func() []string {
				GinkgoHelper()
				return slices.DeleteFunc(
					MustSucceed(partIterFiles(r.disk)),
					func(f string) bool { return !strings.HasSuffix(f, ".part") },
				)
			}
			before := parts()
			if fresh {
				// A write reads the newest part record of the clock to tell that it
				// stores its own stamps, so it comes before the reopen that empties
				// the part cache.
				partSwitchCommit(
					ctx, r.db, partLoadSpan(500, 10), partSwitchClock, keys[1:]...,
				)
			}
			r.reopen(ctx)
			Expect(parts()).To(Equal(before), "the records of the write stay in memory")

			landed := make(chan struct{})
			r.hook.set(at, func() {
				defer GinkgoRecover()
				defer close(landed)
				for range switches {
					r.switchHead(ctx)
				}
				r.barrier(ctx)
			}, nil)
			Expect(r.db.Delete(keys)).To(Succeed())
			select {
			case <-landed:
			case <-time.After(5 * time.Second):
				Fail("the removal of the channels reads no part")
			}
			r.hook.set(0, nil, nil)
			removed := func(g Gomega) {
				for _, key := range keys {
					dir := strconv.Itoa(int(key))
					g.Expect(r.disk.Exists(dir)).To(BeFalse(), dir)
				}
			}
			Eventually(removed).WithContext(ctx).WithTimeout(10 * time.Second).
				Should(Succeed())

			expectNew := func() {
				GinkgoHelper()
				for _, key := range []cesium.ChannelKey{keys[1], keys[channels]} {
					fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, key))
					got := make([]float64, 0, 3)
					for _, s := range fr.Get(key).Series {
						got = append(got, s.Unmarshal[float64]()...)
					}
					Expect(got).To(Equal([]float64{900, 901, 902}), "key %d", key)
				}
				Expect(partSwitchSeconds(ctx, r.db, partSwitchClock)).
					To(Equal(partSwitchSpan(900, 903)))
			}
			r.reopen(ctx)
			partSwitchCommit(
				ctx, r.db, partLoadSpan(900, 3), partSwitchClock, keys[1:]...,
			)
			expectNew()
			for range 3 {
				r.switchHead(ctx)
			}
			r.reopen(ctx)
			expectNew()
			r.close(ctx)
			// Four parts held the records of the channels, beside one other record
			// each.
			after := parts()
			gone := slices.DeleteFunc(before, func(f string) bool {
				return slices.Contains(after, f)
			})
			Expect(len(gone)).To(BeNumerically(">=", 4), "parts that a switch let go")
		},
		func(at, switches int, fresh bool) string {
			return fmt.Sprintf(
				"part call %d, %d switches, records in memory: %t",
				at, switches, fresh,
			)
		},
		Entry(nil, 0, 1, false),
		Entry(nil, 1, 1, false),
		Entry(nil, 2, 2, false),
		Entry(nil, 0, 1, true),
		Entry(nil, 1, 2, true),
	)
})
