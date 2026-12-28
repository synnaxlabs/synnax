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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the kept stretch of a clock", func() {
	const index, data cesium.ChannelKey = 1, 2
	keys := []cesium.ChannelKey{index, data}
	var db *cesium.DB
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithLogFileSize(minLogFileSize),
		))
		DeferCleanup(StartRun(db.Run))
	})
	// sessionFrom writes a sample of each key at each of the seconds in one writer that
	// starts at second start, then commits and closes.
	sessionFrom := func(ctx context.Context, start int, seconds ...int) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, int64(s)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    telem.TimeStamp(start) * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: index, DataType: telem.Int64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// session writes as sessionFrom does, in a writer that starts at the first second.
	session := func(ctx context.Context, seconds ...int) {
		GinkgoHelper()
		sessionFrom(ctx, seconds[0], seconds...)
	}
	// alignments returns the alignment of the stamp at each second.
	alignments := func(ctx context.Context) map[int]telem.Alignment {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index))
		of := make(map[int]telem.Alignment)
		for _, s := range fr.Get(index).Series {
			for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
				of[int(stamp/telem.SecondTS)] = s.Alignment.AddSamples(uint32(i))
			}
		}
		return of
	}

	DescribeTable("Should take a new number for a session more than 1.5 steps of the "+
		"clock after a session of one stamp that a gap broke off", func(
		ctx SpecContext,
		broken, after int,
	) {
		session(ctx, 10, 11, 12)
		session(ctx, broken)
		session(ctx, after)
		of := alignments(ctx)
		Expect(of[broken].SampleIndex()).To(BeZero())
		Expect(of[broken].DomainIndex()).ToNot(Equal(of[12].DomainIndex()))
		Expect(of[after].SampleIndex()).To(BeZero())
		Expect(of[after].DomainIndex()).ToNot(Equal(of[broken].DomainIndex()))
	},
		Entry("88 steps, then 200 steps", 100, 300),
		Entry("8 steps, then 20 steps", 20, 40),
	)

	DescribeTable("Should report the first commit of a session that goes on with the "+
		"kept stretch from the stamp after the last stamp of the stretch", func(
		ctx SpecContext,
		first int,
	) {
		session(ctx, 1000, 1001)
		session(ctx, 100, 110, 120)
		var changes []cesium.HistoryChange
		DeferCleanup(db.OnHistoryChange(
			func(_ context.Context, c cesium.HistoryChange) {
				changes = append(changes, c)
			},
		))
		session(ctx, first, first+1)
		of := alignments(ctx)
		Expect(of[first]).To(Equal(of[120].AddSamples(1)))
		tr := (120*telem.SecondTS + 1).Range(
			telem.TimeStamp(first+1)*telem.SecondTS + 1,
		)
		Expect(changes).To(ConsistOf(
			cesium.HistoryChange{Key: index, TimeRange: tr, Kind: cesium.HistoryAdded},
			cesium.HistoryChange{Key: data, TimeRange: tr, Kind: cesium.HistoryAdded},
		))
	},
		Entry("one step after", 130),
		Entry("less than 1.5 steps after", 134),
	)

	DescribeTable("Should take a new number for a session whose first stamp is 1.5 "+
		"steps or more after the last stamp of the kept stretch", func(
		ctx SpecContext,
		start, first int,
	) {
		session(ctx, 100, 110, 120)
		sessionFrom(ctx, start, first, first+1)
		of := alignments(ctx)
		Expect(of[first].SampleIndex()).To(BeZero())
		Expect(of[first].DomainIndex()).ToNot(Equal(of[120].DomainIndex()))
	},
		Entry("1.5 steps after", 135, 135),
		Entry("3 steps after", 150, 150),
		Entry("1.5 steps after, from a writer that starts one step after", 130, 135),
	)

	It(
		"Should go on with the kept stretch in a session whose writer starts in "+
			"the gap before its first stamp",
		func(ctx SpecContext) {
			session(ctx, 100, 110, 120)
			sessionFrom(ctx, 125, 130, 140)
			of := alignments(ctx)
			Expect(of[130]).To(Equal(of[120].AddSamples(1)))
			Expect(of[140]).To(Equal(of[120].AddSamples(2)))
		},
	)
})
