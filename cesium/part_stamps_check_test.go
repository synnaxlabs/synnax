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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// partStampsSize is the number of samples of each commit of the clock.
	partStampsSize = 10
	// partStampsFirst is the first of the data keys that each take one write.
	partStampsFirst cesium.ChannelKey = 100
)

// partStampsClock commits the clock five times and returns the seconds that it holds.
// It moves two switches past the first three commits, so a part holds at least the
// first two while the live log holds the rest. With domains, each commit has a domain
// of its own, 10 s after the one before it. Without, one writer makes them all in one
// domain with no gap, and its last segment is open at the switches.
func partStampsClock(ctx context.Context, r *partLoadRun, domains bool) []float64 {
	GinkgoHelper()
	var (
		w     *cesium.Writer
		all   = make([]float64, 0, 5*partStampsSize)
		every = partStampsSize
		keys  = []cesium.ChannelKey{partDelIndex, partDelData}
	)
	if domains {
		every = 2 * partStampsSize
	}
	for i := range 5 {
		if i == 3 {
			partStampsSwitch(ctx, r, i)
		}
		stamps := make([]telem.TimeStamp, partStampsSize)
		values := make([]float64, partStampsSize)
		for j := range stamps {
			second := 100 + every*i + j
			stamps[j] = telem.TimeStamp(second) * telem.SecondTS
			values[j] = float64(second)
		}
		if w == nil {
			w = MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    partDelIndex,
				Start:    stamps[0],
				Types:    partDelTypes,
			}))
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		all = append(all, values...)
		if domains || i == 4 {
			Expect(w.Close(ctx)).To(Succeed())
			w = nil
		}
	}
	found := set.New[uint32]()
	fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, partDelIndex))
	for _, s := range fr.Get(partDelIndex).Series {
		found.Add(s.Alignment.DomainIndex())
	}
	want := 1
	if domains {
		want = 5
	}
	Expect(found).To(HaveLen(want), "the domains of the clock")
	return all
}

// partStampsSwitch moves the records of the first commits of the clock to a part, and
// expects that a part holds at least two of them, which the live log then lacks.
func partStampsSwitch(ctx context.Context, r *partLoadRun, commits int) {
	GinkgoHelper()
	r.switchHead(ctx)
	r.switchHead(ctx)
	r.barrier(ctx)
	head, _ := partedNewest(r.disk)
	_, snap := MustSucceed2(checkpoint.Read(r.disk, head))
	live := 0
	for _, ch := range snap.Channels {
		if ch.Key == partDelIndex {
			for range ch.All() {
				live++
			}
		}
	}
	Expect(commits-live).To(BeNumerically(">=", 2), "clock records in the part")
}

// partStampsWrite writes values, which are the seconds of stored stamps, to key against
// those stamps, and returns the samples that key then has at them.
func partStampsWrite(
	ctx context.Context,
	r *partLoadRun,
	key cesium.ChannelKey,
	values []float64,
) ([]float64, error) {
	GinkgoHelper()
	first, last := values[0], values[len(values)-1]
	w, err := r.db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{key},
		Clock:    partDelIndex,
		Start:    telem.TimeStamp(first) * telem.SecondTS,
		Types: testutil.Types(
			testutil.Channel{
				Key:      partDelIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			testutil.Channel{Key: key, Index: partDelIndex, DataType: telem.Float64T},
		),
	})
	if err != nil {
		return nil, err
	}
	if _, _, err = w.Write(
		ctx, telem.UnaryFrame(key, telem.NewSeries(values)), nil,
	); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	if err = errors.Join(err, w.Close(ctx)); err != nil {
		return nil, err
	}
	// A read that starts inside the samples shows a wrong stamp.
	half := values[len(values)/2:]
	Expect(r.values(
		ctx, key, partLoadSpan(int(half[0]), int(last-half[0])+1),
	)).To(Equal(half), "the second half of %v", values)
	return r.values(ctx, key, partLoadSpan(int(first), int(last-first)+1)), nil
}

var _ = Describe("Check: a write against stored stamps in a part and in the live log",
	func() {
		DescribeTable("Should take each span of the stamps",
			func(ctx SpecContext, domains bool, deleted int, reopen bool) {
				r := newPartLoadRun(ctx, 1)
				stored := partStampsClock(ctx, r, domains)
				if deleted > 0 {
					// The rest of the first segment is a new record in the live log,
					// before the second segment in the part.
					Expect(r.db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{partDelIndex, partDelData},
						nil,
						partLoadSpan(100, deleted),
					)).To(Succeed())
					stored = stored[deleted:]
				}
				if reopen {
					r.reopen(ctx)
				}
				var (
					key      = partStampsFirst
					failures []string
				)
				for from := 0; from < len(stored); from += 4 {
					for to := from + 1; to <= len(stored); to += 5 {
						want := stored[from:to]
						got, err := partStampsWrite(ctx, r, key, want)
						if fmt.Sprint(got) != fmt.Sprint(want) {
							failures = append(failures, fmt.Sprintf(
								"%v: %v, %v", want, got, err,
							))
						}
						key++
					}
				}
				Expect(failures).To(BeEmpty())
				r.close(ctx)
			},
			Entry("in one domain", false, 0, false),
			Entry("in one domain, after an open", false, 0, true),
			Entry("in one domain, from the rest of a cut segment", false, 5, false),
			Entry("in one domain, from that rest after an open", false, 5, true),
			Entry("in a domain for each commit", true, 0, false),
			Entry("in a domain for each commit, after an open", true, 0, true),
			Entry("in those domains, from the rest of a cut segment", true, 5, false),
		)
	})
