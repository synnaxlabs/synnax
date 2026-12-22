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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: a writer that goes on after another stretch", func() {
	const clock, data cesium.ChannelKey = 1, 2
	var db *cesium.DB
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})

	config := func(at telem.TimeStamp, keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Start:    at * telem.SecondTS,
			Bounded:  true,
			Types: testutil.Types(
				testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: clock, DataType: telem.Uint8T},
			),
		}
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
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeriesV(values...),
			},
		), nil))
	}
	writeClock := func(ctx SpecContext, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			clock, telem.NewSeriesSecondsTSV(stamps...),
		), nil))
	}
	// finish stores the samples of w and closes it.
	finish := func(ctx SpecContext, w *cesium.Writer) {
		GinkgoHelper()
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// refuse checks that the commit of w fails as a conflict with another writer.
	refuse := func(ctx SpecContext, w *cesium.Writer) {
		GinkgoHelper()
		Expect(w.Commit(ctx, nil)).Error().To(MatchError(validate.ErrValidation))
		Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
	}
	stored := func(ctx SpecContext) (values []uint8) {
		GinkgoHelper()
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		for _, s := range frame.Get(data).Series {
			values = append(values, s.Unmarshal[uint8]()...)
		}
		return values
	}
	// reopens runs body on a new database, and checks that the data channel holds want
	// after it, also when the database opens again.
	reopens := func(
		ctx SpecContext,
		opts []cesium.Option,
		want []uint8,
		body func(),
	) {
		GinkgoHelper()
		fs := xfs.NewMem()
		db = openDBOnFS(ctx, fs, opts...)
		stop := StartRun(db.Run)
		body()
		Expect(stored(ctx)).To(Equal(want))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs, opts...)
		Expect(stored(ctx)).To(Equal(want))
	}
	layouts := []TableEntry{
		Entry("on the old layout, with an open file of the clock"),
		Entry("on the old layout, with a full file of the clock",
			cesium.WithFileSizeCap(24*telem.Byte),
		),
		Entry("on the pointer log, with an open file of the clock",
			cesium.WithPointerLog(),
		),
		Entry("on the pointer log, with a full file of the clock",
			cesium.WithPointerLog(), cesium.WithFileSizeCap(24*telem.Byte),
		),
	}

	DescribeTable("Should refuse samples after a stretch that another writer stored",
		func(ctx SpecContext, opts ...cesium.Option) {
			reopens(ctx, opts, []uint8{30, 31, 32, 80, 81}, func() {
				first := MustSucceed(db.OpenWriter(ctx, config(30, clock, data)))
				write(ctx, first, 30, 31, 32)
				MustSucceed2(first.Commit(ctx, nil))
				second := MustSucceed(db.OpenWriter(ctx, config(70, clock)))
				writeClock(ctx, second, 70, 71)
				finish(ctx, second)

				write(ctx, first, 80, 81)
				refuse(ctx, first)
				Expect(stored(ctx)).To(Equal([]uint8{30, 31, 32}))
				next := MustSucceed(db.OpenWriter(ctx, config(80, clock, data)))
				write(ctx, next, 80, 81)
				finish(ctx, next)
			})
		},
		layouts,
	)

	DescribeTable("Should refuse samples after the start of another open writer",
		func(ctx SpecContext, opts ...cesium.Option) {
			reopens(ctx, opts, []uint8{30, 31, 32}, func() {
				first := MustSucceed(db.OpenWriter(ctx, config(30, clock, data)))
				write(ctx, first, 30, 31, 32)
				MustSucceed2(first.Commit(ctx, nil))
				second := MustSucceed(db.OpenWriter(ctx, config(70, clock)))
				writeClock(ctx, second, 70, 71)

				write(ctx, first, 80, 81)
				refuse(ctx, first)
				finish(ctx, second)
			})
		},
		layouts,
	)

	DescribeTable("Should refuse a writer that starts between two samples of another",
		func(ctx SpecContext, opts ...cesium.Option) {
			reopens(ctx, opts, []uint8{30, 31, 32, 80, 81}, func() {
				first := MustSucceed(db.OpenWriter(ctx, config(30, clock, data)))
				write(ctx, first, 30, 31, 32)
				MustSucceed2(first.Commit(ctx, nil))
				write(ctx, first, 80, 81)
				finish(ctx, first)

				Expect(db.OpenWriter(ctx, config(50, clock))).Error().
					To(MatchError(validate.ErrValidation))
			})
		},
		layouts,
	)
})
