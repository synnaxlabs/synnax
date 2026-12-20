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
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// partGapWant returns the values of the workload less cut, with the writes that start
// at each second of added. A write of ten samples from a holds the stamps from a s to
// a+9 s, and the value of each is its stamp in seconds, negated.
func partGapWant(cut telem.TimeRange, added ...int) []float64 {
	var out []float64
	for s := range 1000 {
		stamp := telem.TimeStamp(s) * telem.SecondTS
		commit := s/100 - 1
		if commit >= 0 && commit < partDelCommits && s%100 < 10 &&
			!cut.ContainsStamp(stamp) {
			out = append(out, float64(s))
		}
		for _, a := range added {
			if s >= a && s < a+10 {
				out = append(out, -float64(s))
			}
		}
	}
	return out
}

// partGapWrite writes ten samples to the workload keys from start seconds, and commits.
func partGapWrite(ctx context.Context, db *cesium.DB, start int) error {
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    partDelIndex,
		Start:    telem.TimeStamp(start) * telem.SecondTS,
		Types:    partDelTypes,
	})
	if err != nil {
		return err
	}
	stamps := make([]telem.TimeStamp, 10)
	values := make([]float64, 10)
	for j := range stamps {
		stamps[j] = telem.TimeStamp(start+j) * telem.SecondTS
		values[j] = -float64(start + j)
	}
	if _, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeries(values),
	}), nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	return errors.Join(err, w.Close(ctx))
}

// partGapIterate reads the data key of db with an iterator in steps of chunk samples,
// forward or back, and returns the values in time order.
func partGapIterate(
	ctx context.Context,
	db *cesium.DB,
	chunk int64,
	back bool,
) []float64 {
	GinkgoHelper()
	iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
		Channels:      []cesium.ChannelKey{partDelIndex, partDelData},
		Bounds:        telem.TimeRangeMax,
		AutoChunkSize: chunk,
	}))
	seek, move := iter.SeekFirst, iter.Next
	if back {
		seek, move = iter.SeekLast, iter.Prev
	}
	Expect(seek(ctx)).To(BeTrue())
	var steps [][]float64
	for move(ctx, cesium.AutoSpan) {
		step := make([]float64, 0, chunk)
		for _, s := range iter.Value().Get(partDelData).Series {
			step = append(step, s.Unmarshal[float64]()...)
		}
		steps = append(steps, step)
	}
	Expect(iter.Error()).To(Succeed())
	Expect(iter.Close()).To(Succeed())
	if back {
		slices.Reverse(steps)
	}
	return slices.Concat(steps...)
}

var _ = Describe("Check: writes around parted segments that a delete cut", func() {
	DescribeTable(
		"Should take a write into the cut and refuse one into stored data, before and "+
			"after a reopen, and read every sample in order",
		func(ctx SpecContext, sizeCap telem.Size) {
			wl := openPartWorkload(ctx, sizeCap)
			keys := []cesium.ChannelKey{partDelIndex, partDelData}
			// The delete trims the tail of commit 1 and the head of commit 4, and takes
			// out commits 2 and 3.
			cut := telem.NewRangeSeconds(205, 505)
			Expect(wl.db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
			check := func(want []float64) {
				GinkgoHelper()
				Expect(partDelRead(ctx, wl.db)).To(Equal(want), "a read")
				for _, chunk := range []int64{3, 1000} {
					Expect(partGapIterate(ctx, wl.db, chunk, false)).
						To(Equal(want), "an iterator forward in steps of %d", chunk)
					Expect(partGapIterate(ctx, wl.db, chunk, true)).
						To(Equal(want), "an iterator back in steps of %d", chunk)
				}
			}
			conflict := MatchError(domain.ErrWriteConflict)

			Expect(partGapWrite(ctx, wl.db, 250)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 400)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 605)).To(conflict, "a start in commit 5")
			Expect(partGapWrite(ctx, wl.db, 500)).To(conflict, "a write over commit 4")
			Expect(partGapWrite(ctx, wl.db, 245)).To(conflict, "a write over a write")
			want := partGapWant(cut, 250, 400)
			check(want)
			wl.switchHead(ctx)
			wl.barrier(ctx)
			check(want)

			wl.reopen(ctx)
			check(want)
			Expect(partGapWrite(ctx, wl.db, 350)).To(Succeed())
			Expect(partGapWrite(ctx, wl.db, 105)).To(conflict, "a start in commit 0")
			Expect(partGapWrite(ctx, wl.db, 405)).To(conflict, "a start in a write")
			Expect(partGapWrite(ctx, wl.db, 345)).To(conflict, "a write over a write")
			want = partGapWant(cut, 250, 350, 400)
			check(want)
			wl.switchHead(ctx)
			wl.barrier(ctx)
			check(want)
			wl.reopen(ctx)
			check(want)
			wl.close(ctx)
		},
		Entry("segments of three commits", 200*telem.Byte),
		Entry("a segment for each commit", 1*telem.Byte),
	)
})
