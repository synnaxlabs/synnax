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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// After a short disconnect, the Driver opens a new live writer. A second writer, behind
// it, stores the samples that the Driver kept while it had no connection.
var _ = Describe("Check: the samples of a short disconnect", func() {
	const clock, data cesium.ChannelKey = 1, 2
	// outage is the time between two live sessions: the stamps of the first one, the
	// stamps that it missed, and the first stamp of the next one, in seconds.
	type outage struct {
		before, missed []telem.TimeStamp
		next           telem.TimeStamp
	}
	var (
		db     *cesium.DB
		steady = outage{
			before: []telem.TimeStamp{10, 11, 12},
			missed: []telem.TimeStamp{13, 14},
			next:   15,
		}
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})

	openLive := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, data},
			Clock:    clock,
			Start:    start * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: clock, DataType: telem.Uint8T},
			),
		}))
	}
	write := func(ctx SpecContext, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		values := make([]uint8, len(stamps))
		for i, t := range stamps {
			values[i] = uint8(t)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
				telem.NewSeriesV(values...),
			},
		), nil))
	}
	commit := func(ctx SpecContext, w *cesium.Writer) {
		GinkgoHelper()
		MustSucceed2(w.Commit(ctx, nil))
	}
	// storeMissed stores the samples that o missed behind the live writer.
	storeMissed := func(ctx SpecContext, o outage) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, data},
			Clock:    clock,
			Start:    o.missed[0] * telem.SecondTS,
			Bounded:  true,
			Types: testutil.Types(
				testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: clock, DataType: telem.Uint8T},
			),
		}))
		write(ctx, w, o.missed...)
		commit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
	}
	expectStored := func(ctx SpecContext, want []telem.TimeStamp) {
		GinkgoHelper()
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
		var stamps, values []telem.TimeStamp
		for _, s := range frame.Get(clock).Series {
			for _, t := range s.Unmarshal[telem.TimeStamp]() {
				stamps = append(stamps, t/telem.SecondTS)
			}
		}
		for _, s := range frame.Get(data).Series {
			for _, v := range s.Unmarshal[uint8]() {
				values = append(values, telem.TimeStamp(v))
			}
		}
		Expect(values).To(Equal(want))
		Expect(stamps).To(Equal(want))
	}
	// disconnect stores one session, and opens the next at the end of o. body stores
	// the first sample of that session, and the samples that o missed.
	disconnect := func(
		ctx SpecContext,
		opts []cesium.Option,
		o outage,
		body func(live *cesium.Writer),
	) {
		GinkgoHelper()
		fs := xfs.NewMem()
		db = openDBOnFS(ctx, fs, opts...)
		stop := StartRun(db.Run)
		live := openLive(ctx, o.before[0])
		write(ctx, live, o.before...)
		commit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())

		live = openLive(ctx, o.next)
		body(live)
		write(ctx, live, o.next+1)
		commit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		want := slices.Concat(
			o.before, o.missed, []telem.TimeStamp{o.next, o.next + 1},
		)
		expectStored(ctx, want)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs, opts...)
		expectStored(ctx, want)
	}
	layouts := []TableEntry{
		Entry("on the old layout, with room in the file of the clock"),
		Entry("on the old layout, with a full file of the clock",
			cesium.WithFileSizeCap(24*telem.Byte),
		),
		Entry("on the pointer log, with room in the file of the clock",
			cesium.WithPointerLog(),
		),
		Entry("on the pointer log, with a full file of the clock",
			cesium.WithPointerLog(), cesium.WithFileSizeCap(24*telem.Byte),
		),
	}

	DescribeTable("Should store them after the first commit of the new live writer",
		func(ctx SpecContext, opts ...cesium.Option) {
			disconnect(ctx, opts, steady, func(live *cesium.Writer) {
				write(ctx, live, steady.next)
				commit(ctx, live)
				storeMissed(ctx, steady)
			})
		},
		layouts,
	)

	DescribeTable("Should store them while the live writer has an uncommitted write",
		func(ctx SpecContext, opts ...cesium.Option) {
			disconnect(ctx, opts, steady, func(live *cesium.Writer) {
				write(ctx, live, steady.next)
				storeMissed(ctx, steady)
				commit(ctx, live)
			})
		},
		layouts,
	)

	DescribeTable("Should store them before the first write of the new live writer",
		func(ctx SpecContext, opts ...cesium.Option) {
			disconnect(ctx, opts, steady, func(live *cesium.Writer) {
				storeMissed(ctx, steady)
				write(ctx, live, steady.next)
				commit(ctx, live)
			})
		},
		layouts,
	)

	DescribeTable("Should store one after a last step that is longer than the others",
		func(ctx SpecContext, opts ...cesium.Option) {
			uneven := outage{
				before: []telem.TimeStamp{10, 11, 14},
				missed: []telem.TimeStamp{15},
				next:   16,
			}
			disconnect(ctx, opts, uneven, func(live *cesium.Writer) {
				write(ctx, live, uneven.next)
				commit(ctx, live)
				storeMissed(ctx, uneven)
			})
		},
		layouts,
	)
})
