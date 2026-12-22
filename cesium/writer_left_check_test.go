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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the writer that a waiting writer waited for", func() {
	const s = telem.SecondTS
	var (
		root        fs.FS
		db          *cesium.DB
		stop        func()
		clock, data cesium.ChannelKey
		chTypes     map[cesium.ChannelKey]telem.DataType
	)
	openDB := func(ctx SpecContext) {
		GinkgoHelper()
		db = openDBOnFS(ctx, root, cesium.WithClockKeys((&clockLease{}).take))
		db.SetRecordedClocks([]cesium.ChannelKey{clock})
		stop = StartRun(db.Run)
	}
	closeDB := func(ctx SpecContext) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		root = fs.NewMem()
		clock, data = GenerateChannelKey(), GenerateChannelKey()
		chTypes = map[cesium.ChannelKey]telem.DataType{
			clock: telem.TimestampT,
			data:  telem.Int64T,
		}
		openDB(ctx)
		DeferCleanup(closeDB)
	})
	open := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:   []cesium.ChannelKey{clock, data},
			Types:      chTypes,
			Clock:      clock,
			Start:      start,
			Inheriting: true,
		}))
	}
	frame := func(stamp telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesV(stamp), telem.NewSeriesV(int64(stamp / s)),
			},
		)
	}
	put := func(ctx context.Context, w *cesium.Writer, stamp telem.TimeStamp) {
		GinkgoHelper()
		mustWrite(ctx, w, frame(stamp))
		mustCommit(ctx, w)
	}
	// store stores a sample at stamp with w, which then closes.
	store := func(ctx context.Context, w *cesium.Writer, stamp telem.TimeStamp) {
		GinkgoHelper()
		put(ctx, w, stamp)
		Expect(w.Close(ctx)).To(Succeed())
	}
	// expectMoved sends 30 s on late, and expects the stamps want and one moved sample.
	expectMoved := func(
		ctx context.Context,
		late *cesium.Writer,
		want ...telem.TimeStamp,
	) {
		GinkgoHelper()
		put(ctx, late, 30*s)
		moved, _ := late.TakeMoved()
		var got []telem.TimeStamp
		for _, series := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
			Get(clock).Series {
			got = append(got, series.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(got).To(Equal(want))
		Expect(moved).To(HaveLen(1))
		Expect(late.Close(ctx)).To(Succeed())
	}

	DescribeTable("Should move a sample past the writer that it waited for, after an "+
		"earlier writer stored 100 s",
		func(ctx SpecContext, between bool) {
			first := open(ctx, 0)
			silent := open(ctx, 0)
			store(ctx, first, 100*s)
			// holder opens after first closed, and late waits for holder.
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(50*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			if between {
				// silent takes the channel, stores nothing, and closes.
				mustWrite(ctx, silent, frame(20*s))
			}
			Expect(silent.Close(ctx)).To(Succeed())
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		Entry("with no writer between them", false),
		Entry("with a writer between them that waited for the earlier one and stored "+
			"nothing", true),
	)

	DescribeTable("Should move a sample past the writer that it waited for, also when "+
		"a writer that stored nothing went on after the stored 100 s",
		func(ctx SpecContext, restart, between bool) {
			store(ctx, open(ctx, 0), 100*s)
			if restart {
				closeDB(ctx)
				openDB(ctx)
			}
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(50*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			if between {
				Expect(open(ctx, 101*s).Close(ctx)).To(Succeed())
			}
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		Entry("in one open of the database, with no writer between", false, false),
		Entry("in one open of the database", false, true),
		Entry("after a restart, with no writer between", true, false),
		Entry("after a restart", true, true),
	)

	DescribeTable("Should move a sample past the latest one of the writers that were "+
		"open at the same time",
		func(ctx SpecContext, earlier bool) {
			var after []telem.TimeStamp
			if earlier {
				store(ctx, open(ctx, 0), 100*s)
				after = append(after, 100*s)
			}
			holder := open(ctx, 0)
			mustWrite(ctx, holder, frame(60*s))
			late := open(ctx, 0)
			mustCommit(ctx, holder)
			Expect(holder.Close(ctx)).To(Succeed())
			store(ctx, open(ctx, 0), 50*s)
			expectMoved(ctx, late, append(
				[]telem.TimeStamp{50 * s, 60 * s, 60*s + 1}, after...,
			)...)
		},
		Entry("with no earlier writer", false),
		Entry("with an earlier writer that stored 100 s", true),
	)

	DescribeTable("Should move a sample past the last writer that it waited for, after "+
		"one that stored nothing closed",
		func(ctx SpecContext, start telem.TimeStamp, handoff bool) {
			store(ctx, open(ctx, 0), 100*s)
			silent := open(ctx, start)
			late := open(ctx, 0)
			if handoff {
				holder := open(ctx, 0)
				Expect(db.Handoff(ctx, clock, silent, holder)).To(Succeed())
				Expect(silent.Close(ctx)).To(Succeed())
				store(ctx, holder, 50*s)
			} else {
				Expect(silent.Close(ctx)).To(Succeed())
				store(ctx, open(ctx, 0), 50*s)
			}
			expectMoved(ctx, late, 50*s, 50*s+1, 100*s)
		},
		// Only a writer that starts after the stored 100 s goes on with their segment.
		// One with no start starts now.
		Entry("that started before the stored 100 s", 1*s, false),
		Entry("that started after the stored 100 s", 101*s, false),
		Entry("that had no start", 0*s, false),
		Entry("that started before the stored 100 s and handed off", 1*s, true),
		Entry("that started after the stored 100 s and handed off", 101*s, true),
		Entry("that had no start and handed off", 0*s, true),
	)
})
