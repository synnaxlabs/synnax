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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// smallSamples makes a data segment of 2,400 bytes, less than one block of 4 KiB.
const smallSamples = 300

// smallCut deletes a third of the samples of commit 1, and smallAll each of them.
var (
	smallCut = telem.TimeRange{Start: waitStamp(1, 100), End: waitStamp(1, 200)}
	smallAll = telem.TimeRange{Start: waitStamp(1, 0), End: waitStamp(1, smallSamples)}
)

// smallValues returns the values of commits 0 to 2 that cut does not delete.
func smallValues(cut telem.TimeRange) []float64 {
	var out []float64
	for i := range 3 {
		for j := range smallSamples {
			if !cut.ContainsStamp(waitStamp(i, j)) {
				out = append(out, waitValue(i, j))
			}
		}
	}
	return out
}

var _ = Describe("Check: a delete inside a segment of less than one block", func() {
	// openSmall opens a DB on fs with three commits, each in a small segment of its
	// own.
	openSmall := func(ctx context.Context, w *waitDB) {
		GinkgoHelper()
		w.samples = smallSamples
		w.clock = timetestutil.NewClock(time.Unix(1_000_000, 0))
		w.open(ctx)
		Expect(w.db.CreateChannel(
			ctx,
			cesium.Channel{Key: waitIndex, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: waitData, Index: waitIndex, DataType: telem.Float64T},
			cesium.Channel{Key: waitNudge, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		w.write(ctx, 0, 1, 2)
		w.switchHead(ctx)
		Expect(waitSegments(w.files())).To(Equal(3))
	}
	remove := func(ctx context.Context, w *waitDB, tr telem.TimeRange) {
		GinkgoHelper()
		Expect(w.db.DeleteTimeRange(ctx, []cesium.ChannelKey{waitData}, nil, tr)).
			To(Succeed())
	}

	It("Should hide the deleted samples with no rewrite, rewrite a larger segment "+
		"after it, and remove its file once each sample is dead", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		w := &waitDB{disk: disk, fs: disk, rate: 1}
		openSmall(ctx, w)
		before, pending := waitKept(w.files()), w.clock.Pending()
		remove(ctx, w, smallCut)
		cut := smallValues(smallCut)
		Expect(w.read(ctx)).To(Equal(cut))
		Consistently(func(g Gomega) {
			g.Expect(w.clock.Pending()).To(Equal(pending), "a rewrite that waits")
			g.Expect(waitKept(w.files())).To(Equal(before))
		}).WithTimeout(300 * time.Millisecond).Should(Succeed())
		w.drain(ctx)
		Expect(waitKept(w.files())).To(Equal(before))
		w.close(ctx)
		w.open(ctx)
		Expect(w.read(ctx)).To(Equal(cut))

		w.samples = 0
		w.write(ctx, 3)
		w.drain(ctx)
		large := waitKept(w.files())
		Expect(waitSegments(large)).To(Equal(4))
		remove(ctx, w, telem.TimeRange{
			Start: waitStamp(3, 0),
			End:   waitStamp(3, waitSamples/2),
		})
		w.drain(ctx)
		after := waitKept(w.files())
		Expect(waitSegments(after)).To(Equal(4))
		Expect(after).ToNot(Equal(large), "the rewrite of the large segment")
		for name, size := range before {
			if strings.HasPrefix(name, "2/") {
				Expect(after).To(HaveKeyWithValue(name, size))
			}
		}

		remove(ctx, w, smallAll)
		w.drain(ctx)
		Expect(waitSegments(w.files())).To(Equal(3), "the file of the dead segment")
		want := smallValues(smallAll)
		for j := waitSamples / 2; j < waitSamples; j++ {
			want = append(want, waitValue(3, j))
		}
		Expect(w.read(ctx)).To(Equal(want))
		w.close(ctx)
		w.open(ctx)
		Expect(w.read(ctx)).To(Equal(want))
		Expect(w.errors()).To(BeEmpty())
		w.close(ctx)
	})

	It("Should never read a deleted sample after a crash at any disk call, and remove "+
		"the file of the dead segment", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		im := &rewriteImages{disk: disk}
		w := &waitDB{disk: disk, fs: &rewriteFS{FS: disk, im: im}, rate: rewriteFast}
		openSmall(ctx, w)
		whole := smallValues(telem.TimeRange{})
		cut, gone := smallValues(smallCut), smallValues(smallAll)
		im.expect(whole, cut)
		remove(ctx, w, smallCut)
		im.expect(cut)
		w.switchHead(ctx)
		im.expect(cut, gone)
		remove(ctx, w, smallAll)
		im.expect(gone)
		w.drain(ctx)
		im.expect()
		Expect(w.read(ctx)).To(Equal(gone))
		Expect(waitSegments(w.files())).To(Equal(2))
		Expect(w.errors()).To(BeEmpty())
		w.close(ctx)
		im.check(ctx, func(values []float64) int {
			if len(values) == len(gone) {
				return 2
			}
			return 3
		})
	})
})
