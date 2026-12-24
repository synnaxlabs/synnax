// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A time_of writer whose source loses control", func() {
	var (
		db            *testDB
		data, derived cesium.ChannelKey
		source, timed *writer.Writer
	)
	// writeSource writes the value second at that second, and returns whether w has
	// control of the source.
	writeSource := func(w *writer.Writer, second int64) bool {
		GinkgoHelper()
		return MustSucceed(w.Write(timedFrame(
			w,
			[]telem.TimeStamp{telem.TimeStamp(second)},
			channel.Keys{channel.Key(data)},
			telem.NewSeriesV(second),
		)))
	}
	writeTimed := func(values ...int64) {
		GinkgoHelper()
		for _, v := range values {
			Expect(timed.Write(frame.NewUnary(
				channel.Key(derived),
				telem.NewSeriesV(v),
			))).To(BeTrue())
		}
	}
	openLive := func(ctx SpecContext, mode writer.Mode) *writer.Writer {
		GinkgoHelper()
		cfg := controlConfig("live", 250, channel.Key(data))
		cfg.Mode, cfg.EnableAutoCommit = mode, new(true)
		return MustSucceed(db.svc.Open(ctx, cfg))
	}
	openSource := func(ctx SpecContext) {
		GinkgoHelper()
		cfg := controlConfig("source", 200, channel.Key(data))
		cfg.EnableAutoCommit = new(true)
		source = MustOpen(db.svc.Open(ctx, cfg))
		Expect(writeSource(source, 10)).To(BeTrue())
	}
	openTimed := func(ctx SpecContext) {
		GinkgoHelper()
		cfg := controlConfig("timed", 200, channel.Key(derived))
		cfg.TimeOf, cfg.EnableAutoCommit = channel.Key(data), new(true)
		timed = MustSucceed(db.svc.Open(ctx, cfg))
	}
	expectStored := func(ctx SpecContext, key cesium.ChannelKey, seconds ...int64) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, s := range seconds {
			stamps[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		Expect(db.values(ctx, telem.TimeRangeMax, key)).To(Equal(seconds))
		Expect(db.stamps(ctx, key)).To(Equal(stamps))
	}
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, fs.NewMem())
		data = db.createStored(ctx, telem.Int64T)
		derived = db.createStored(ctx, telem.Int64T)
	})

	DescribeTable(
		"Should drop the samples that wait for a sample that the source did not write",
		func(ctx SpecContext, mode writer.Mode, refused bool, stored ...int64) {
			openSource(ctx)
			openTimed(ctx)
			writeTimed(10, 11, 12)
			Expect(writeSource(source, 11)).To(BeTrue())
			live := openLive(ctx, mode)
			if refused {
				Expect(writeSource(source, 12)).To(BeFalse())
			}
			Expect(writeSource(live, 12)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			Expect(writeSource(source, 13)).To(BeTrue())
			Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, derived, 10, 11)
			expectStored(ctx, data, stored...)
		},
		Entry(
			"a stream-only writer took the turn of a silent source",
			writer.ModeStreamOnly, false, int64(10), int64(11), int64(13),
		),
		Entry(
			"a stream-only writer took the turn of a refused source",
			writer.ModeStreamOnly, true, int64(10), int64(11), int64(13),
		),
		Entry(
			"a writer that stores took the turn of a silent source",
			writer.ModePersistStream, false,
			int64(10), int64(11), int64(12), int64(13),
		),
		Entry(
			"a writer that stores took the turn of a refused source",
			writer.ModePersistStream, true,
			int64(10), int64(11), int64(12), int64(13),
		),
	)

	DescribeTable(
		"Should store the samples ahead of the source when the other writer wrote none",
		func(ctx SpecContext, mode writer.Mode) {
			openSource(ctx)
			openTimed(ctx)
			writeTimed(10, 11, 12)
			Expect(writeSource(source, 11)).To(BeTrue())
			Expect(openLive(ctx, mode).Close()).To(Succeed())
			Expect(writeSource(source, 12)).To(BeTrue())
			writeTimed(13)
			Expect(writeSource(source, 13)).To(BeTrue())
			Expect(timed.Close()).To(Succeed())
			expectStored(ctx, derived, 10, 11, 12, 13)
		},
		Entry("a stream-only writer", writer.ModeStreamOnly),
		Entry("a writer that stores", writer.ModePersistStream),
	)

	It("Should go on at the next stored sample when no sample waits", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		openTimed(ctx)
		writeTimed(10)
		live := openLive(ctx, writer.ModeStreamOnly)
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		for _, second := range []int64{12, 13} {
			Expect(writeSource(source, second)).To(BeTrue())
			writeTimed(second)
		}
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 12, 13)
	})

	It(
		"Should store no later sample when the source writes another channel in the turn",
		func(ctx SpecContext) {
			other := db.createStored(ctx, telem.Int64T)
			cfg := controlConfig("pair", 200, channel.Key(data), channel.Key(other))
			cfg.EnableAutoCommit = new(true)
			pair := MustOpen(db.svc.Open(ctx, cfg))
			writePair := func(second int64) bool {
				GinkgoHelper()
				return MustSucceed(pair.Write(timedFrame(
					pair,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.Keys{channel.Key(data), channel.Key(other)},
					telem.NewSeriesV(second),
					telem.NewSeriesV(second),
				)))
			}
			Expect(writePair(10)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10, 11, 12, 13)
			Expect(writePair(11)).To(BeTrue())
			live := openLive(ctx, writer.ModeStreamOnly)
			Expect(writeSource(live, 12)).To(BeTrue())
			Expect(writePair(12)).To(BeFalse())
			Expect(live.Close()).To(Succeed())
			Expect(writePair(13)).To(BeTrue())
			Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, derived, 10, 11, 12)
			expectStored(ctx, data, 10, 11, 13)
			expectStored(ctx, other, 10, 11, 12, 13)
		},
	)

	It("Should store the samples ahead of a source that took its channel back", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		live := DeferClose(openLive(ctx, writer.ModePersistStream))
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.SetAuthority(writer.Config{
			Authorities: []control.Authority{100},
		})).To(Succeed())
		Expect(writeSource(source, 12)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10, 11, 12, 13)
		Expect(writeSource(source, 13)).To(BeTrue())
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 11, 12, 13)
	})

	It("Should store samples ahead of a source that lost a turn before the open", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		live := openLive(ctx, writer.ModeStreamOnly)
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		openTimed(ctx)
		writeTimed(10, 12, 13)
		Expect(writeSource(source, 12)).To(BeTrue())
		Expect(writeSource(source, 13)).To(BeTrue())
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 12, 13)
	})

	DescribeTable(
		"Should keep the domain of a source whose time_of writer closed before the turn",
		func(ctx SpecContext, mode writer.Mode, stored ...int64) {
			openSource(ctx)
			openTimed(ctx)
			Expect(timed.Close()).To(Succeed())
			live := openLive(ctx, mode)
			Expect(writeSource(live, 11)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			Expect(writeSource(source, 12)).To(BeTrue())
			series := MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, data),
			).Get(data).
				Series
			Expect(series[len(series)-1].Alignment.DomainIndex()).
				To(Equal(series[0].Alignment.DomainIndex()))
			expectStored(ctx, data, stored...)
		},
		Entry("of a stream-only writer", writer.ModeStreamOnly, int64(10), int64(12)),
		Entry(
			"of a writer that stores",
			writer.ModePersistStream, int64(10), int64(11), int64(12),
		),
	)
})
