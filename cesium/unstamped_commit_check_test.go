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
	"github.com/synnaxlabs/cesium/internal/index"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a shared commit and the data samples that the index does not stamp yet",
	func() {
		const idx, data cesium.ChannelKey = 1, 2
		var (
			db      *cesium.DB
			fs      xfs.FS
			opts    []cesium.Option
			writers []*cesium.Writer
		)
		// closeWriters closes every writer of the spec, then checks each close, so a
		// failed close leaves no writer for a later spec.
		closeWriters := func() {
			GinkgoHelper()
			ws := writers
			writers = nil
			errs := make([]error, 0, len(ws))
			for _, w := range ws {
				errs = append(errs, w.Close())
			}
			for _, err := range errs {
				Expect(err).ToNot(HaveOccurred())
			}
		}
		// closeRefused closes w, which a refusal broke, and checks that the close
		// returns the refusal.
		closeRefused := func(w *cesium.Writer) {
			GinkgoHelper()
			writers = slices.DeleteFunc(
				writers,
				func(o *cesium.Writer) bool { return o == w },
			)
			Expect(w.Close()).To(MatchError(index.ErrDiscontinuous))
		}
		create := func(ctx SpecContext, o ...cesium.Option) {
			GinkgoHelper()
			fs, opts = xfs.NewMem(), o
			db = openDBOnFS(ctx, fs, opts...)
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			DeferCleanup(closeWriters)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
		}
		reopen := func(ctx SpecContext) {
			GinkgoHelper()
			closeWriters()
			Expect(db.Close()).To(Succeed())
			db = openDBOnFS(ctx, fs, opts...)
		}
		open := func(
			ctx SpecContext,
			start telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    start,
			}))
			writers = append(writers, w)
			return w
		}
		write := func(
			ctx SpecContext,
			w *cesium.Writer,
			keys []cesium.ChannelKey,
			series ...telem.Series,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		}
		read := func(ctx SpecContext, tr telem.TimeRange) []int64 {
			GinkgoHelper()
			series := MustSucceed(db.Read(ctx, tr, data)).Get(data)
			out := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}
		// at returns the samples of the data channel that a read of the second that
		// starts at second s returns.
		at := func(ctx SpecContext, s int) []int64 {
			GinkgoHelper()
			return read(ctx, telem.NewRangeSeconds(s, s+1))
		}
		all := func(ctx SpecContext) []int64 {
			GinkgoHelper()
			return read(ctx, telem.TimeRangeMax)
		}
		// commitBeforeStamp opens a holder a of both channels, a holder d of the data
		// channel alone, and a holder c of the index alone. a writes the samples 1 and
		// 2 at 1 s and 2 s, and d writes the sample 40, which the index does not stamp
		// yet. Then a commits. It returns d and c.
		commitBeforeStamp := func(ctx SpecContext) (*cesium.Writer, *cesium.Writer) {
			GinkgoHelper()
			a := open(ctx, 1*telem.SecondTS, idx, data)
			d := open(ctx, 2*telem.SecondTS, data)
			c := open(ctx, 4*telem.SecondTS, idx)
			write(
				ctx,
				a,
				[]cesium.ChannelKey{idx, data},
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[int64](1, 2),
			)
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](40))
			MustSucceed2(a.Commit(ctx, nil))
			Expect(at(ctx, 1)).To(Equal([]int64{1}))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
			return d, c
		}

		DescribeTable("Should store a data sample only at the stamp that the index "+
			"gives it later", func(ctx SpecContext, o ...cesium.Option) {
			create(ctx, o...)
			d, c := commitBeforeStamp(ctx)
			write(ctx, c, []cesium.ChannelKey{idx}, telem.NewSeriesSecondsTSV(4))
			MustSucceed2(c.Commit(ctx, nil))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(at(ctx, 3)).To(BeEmpty())
			Expect(at(ctx, 4)).To(Or(BeEmpty(), Equal([]int64{40})))
			MustSucceed2(d.Commit(ctx, nil))
			expect := func() {
				GinkgoHelper()
				Expect(at(ctx, 1)).To(Equal([]int64{1}))
				Expect(at(ctx, 2)).To(Equal([]int64{2}))
				Expect(at(ctx, 3)).To(BeEmpty())
				Expect(at(ctx, 4)).To(Equal([]int64{40}))
				Expect(all(ctx)).To(Equal([]int64{1, 2, 40}))
			}
			expect()
			reopen(ctx)
			expect()
		},
			Entry("in one file"),
			Entry(
				"when the commit rolls the file over",
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)

		DescribeTable("Should not store a data sample that no stamp reaches when "+
			"its writer closes without a commit", func(
			ctx SpecContext,
			o ...cesium.Option,
		) {
			create(ctx, o...)
			commitBeforeStamp(ctx)
			closeWriters()
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
			reopen(ctx)
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
		},
			Entry("in one file"),
			Entry(
				"when the commit rolls the file over",
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)

		// stampIndex opens one holder of the index alone for each group of stamps, at
		// the first stamp of the group, and writes the group. It returns the holders.
		stampIndex := func(ctx SpecContext, stamps [][]int) []*cesium.Writer {
			GinkgoHelper()
			holders := make([]*cesium.Writer, 0, len(stamps))
			for _, seconds := range stamps {
				ts := make([]telem.TimeStamp, len(seconds))
				for i, s := range seconds {
					ts[i] = telem.TimeStamp(s) * telem.SecondTS
				}
				c := open(ctx, ts[0], idx)
				write(ctx, c, []cesium.ChannelKey{idx}, telem.NewSeries(ts))
				holders = append(holders, c)
			}
			return holders
		}
		// expectData checks that the data channel holds exactly samples, that the
		// sample of the second at each key of at is its value, and that a read of
		// each second from 1 s to 29 s succeeds.
		expectData := func(ctx SpecContext, samples []int64, seconds map[int]int64) {
			GinkgoHelper()
			for s, v := range seconds {
				Expect(at(ctx, s)).To(Equal([]int64{v}))
			}
			for s := 1; s < 30; s++ {
				at(ctx, s)
			}
			Expect(all(ctx)).To(Equal(samples))
		}

		DescribeTable(
			"Should refuse the write of a writer of the data channel alone whose "+
				"samples would take stamps that do not follow its start, and store "+
				"the samples of the other writer at their stamps",
			func(
				ctx SpecContext,
				stampFirst bool,
				stamps [][]int,
				first int,
				start telem.TimeStamp,
				values []int64,
			) {
				create(ctx)
				holders := stampIndex(ctx, stamps)
				commitIndex := func() {
					GinkgoHelper()
					for _, c := range holders {
						MustSucceed2(c.Commit(ctx, nil))
					}
				}
				if stampFirst {
					commitIndex()
				}
				keys := []cesium.ChannelKey{data}
				d := open(ctx, telem.TimeStamp(first)*telem.SecondTS, data)
				e := open(ctx, start, data)
				write(ctx, d, keys, telem.NewSeriesV(int64(10*first)))
				Expect(
					e.Write(
						ctx,
						telem.UnaryFrame(data, telem.NewSeriesV(values...)),
						nil,
					),
				).
					Error().
					To(MatchError(index.ErrDiscontinuous))
				write(ctx, d, keys, telem.NewSeriesV(int64(10*(first+1))))
				if !stampFirst {
					commitIndex()
				}
				MustSucceed2(d.Commit(ctx, nil))
				expect := func() {
					GinkgoHelper()
					expectData(
						ctx,
						[]int64{int64(10 * first), int64(10 * (first + 1))},
						map[int]int64{
							first:     int64(10 * first),
							first + 1: int64(10 * (first + 1)),
						},
					)
				}
				expect()
				closeRefused(e)
				closeWriters()
				expect()
				reopen(ctx)
				expect()
			},
			Entry(
				"past the end of the index domain of its start, before a later domain",
				true,
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				10*telem.SecondTS,
				[]int64{100, 101, 102, 103, 104},
			),
			Entry(
				"from a start between two stamps",
				true,
				[][]int{{10, 11, 12, 13}},
				12,
				10*telem.SecondTS+telem.SecondTS/2,
				[]int64{105},
			),
			Entry(
				"from a start in the gap between two index domains, before the later "+
					"domain",
				true,
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				15*telem.SecondTS,
				[]int64{150, 151},
			),
			Entry(
				"from a start in the gap between two index domains, after the domain "+
					"of the other writer",
				true,
				[][]int{{10, 11, 12}, {20, 21, 22}},
				10,
				15*telem.SecondTS,
				[]int64{150},
			),
			Entry(
				"from a start before the session, past the end of the index domain of "+
					"its start, before the index commits",
				false,
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				10*telem.SecondTS,
				[]int64{100, 101, 102, 103, 104},
			),
			Entry(
				"from a start before the session, between two stamps, before the "+
					"index commits",
				false,
				[][]int{{10, 11, 12, 13}},
				12,
				10*telem.SecondTS+telem.SecondTS/2,
				[]int64{105},
			),
			Entry(
				"from a start before the session, in the gap between two index "+
					"domains, before the index commits",
				false,
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				15*telem.SecondTS,
				[]int64{150, 151},
			),
		)

		DescribeTable(
			"Should store the samples of a shared commit only up to a write that the "+
				"index stamps later at stamps that do not follow its start, and refuse "+
				"the commit of each writer with samples past it",
			func(
				ctx SpecContext,
				stamps [][]int,
				first int,
				start telem.TimeStamp,
				values []int64,
			) {
				create(ctx)
				holders := stampIndex(ctx, stamps)
				keys := []cesium.ChannelKey{data}
				d := open(ctx, telem.TimeStamp(first)*telem.SecondTS, data)
				e := open(ctx, start, data)
				write(ctx, d, keys, telem.NewSeriesV(int64(10*first)))
				write(ctx, e, keys, telem.NewSeriesV(values...))
				write(ctx, d, keys, telem.NewSeriesV(int64(10*(first+1))))
				for _, c := range holders {
					MustSucceed2(c.Commit(ctx, nil))
				}
				Expect(
					d.Commit(ctx, nil),
				).Error().
					To(MatchError(index.ErrDiscontinuous))
				Expect(
					e.Commit(ctx, nil),
				).Error().
					To(MatchError(index.ErrDiscontinuous))
				expect := func() {
					GinkgoHelper()
					expectData(
						ctx,
						[]int64{int64(10 * first)},
						map[int]int64{first: int64(10 * first)},
					)
				}
				expect()
				closeRefused(d)
				closeRefused(e)
				closeWriters()
				expect()
				reopen(ctx)
				expect()
			},
			Entry(
				"from a start in the gap between two index domains, after the domain "+
					"of the other writer",
				[][]int{{10, 11, 12}, {20, 21, 22}},
				10,
				15*telem.SecondTS,
				[]int64{150},
			),
			Entry(
				"from a start between two stamps, after the start of the other writer",
				[][]int{{10, 11, 12, 13}},
				10,
				10*telem.SecondTS+telem.SecondTS/2,
				[]int64{105},
			),
		)

		// When the index commits the seconds after 12 s, and what the writers store,
		// in the checks of two writers of the data channel alone.
		const (
			beforeB = iota
			beforeA
			afterA
		)
		const (
			storesBoth = iota
			refusesA
			misplacesBoth
		)

		DescribeTable(
			"Should judge the writes of two writers of the data channel alone that "+
				"start at 11 s and 15 s by the stamps that the index commits after 12 s",
			func(ctx SpecContext, when int, later []int, outcome int) {
				create(ctx)
				c := open(ctx, 11*telem.SecondTS, idx)
				write(
					ctx,
					c,
					[]cesium.ChannelKey{idx},
					telem.NewSeriesSecondsTSV(11, 12),
				)
				MustSucceed2(c.Commit(ctx, nil))
				keys := []cesium.ChannelKey{data}
				a := open(ctx, 11*telem.SecondTS, data)
				write(ctx, a, keys, telem.NewSeriesV[int64](110, 120))
				MustSucceed2(a.Commit(ctx, nil))
				stampLater := func(step int) {
					GinkgoHelper()
					if step != when {
						return
					}
					ts := make([]telem.TimeStamp, len(later))
					for i, s := range later {
						ts[i] = telem.TimeStamp(s) * telem.SecondTS
					}
					write(ctx, c, []cesium.ChannelKey{idx}, telem.NewSeries(ts))
					MustSucceed2(c.Commit(ctx, nil))
				}
				stampLater(beforeB)
				// b restarts the domain at 15 s only when the index committed 15 s
				// before b wrote. Else b writes at the next position of the domain.
				b := open(ctx, 15*telem.SecondTS, data)
				write(ctx, b, keys, telem.NewSeriesV[int64](150))
				stampLater(beforeA)
				next := telem.UnaryFrame(data, telem.NewSeriesV[int64](151))
				if outcome == refusesA {
					Expect(a.Write(ctx, next, nil)).
						Error().
						To(MatchError(index.ErrDiscontinuous))
				} else {
					MustSucceed2(a.Write(ctx, next, nil))
				}
				stampLater(afterA)
				samples := []int64{110, 120}
				seconds := map[int]int64{11: 110, 12: 120}
				switch outcome {
				case storesBoth:
					MustSucceed2(a.Commit(ctx, nil))
					MustSucceed2(b.Commit(ctx, nil))
					samples = append(samples, 150, 151)
					seconds[15], seconds[16] = 150, 151
				case refusesA:
					MustSucceed2(b.Commit(ctx, nil))
					samples = append(samples, 150)
					seconds[15] = 150
				case misplacesBoth:
					Expect(a.Commit(ctx, nil)).
						Error().
						To(MatchError(index.ErrDiscontinuous))
					Expect(b.Commit(ctx, nil)).
						Error().
						To(MatchError(index.ErrDiscontinuous))
				}
				expectData(ctx, samples, seconds)
				if outcome != storesBoth {
					closeRefused(a)
				}
				if outcome == misplacesBoth {
					closeRefused(b)
				}
				closeWriters()
				expectData(ctx, samples, seconds)
				reopen(ctx)
				expectData(ctx, samples, seconds)
			},
			Entry(
				"when the index stamps 15 s straight after 12 s after both writes",
				afterA,
				[]int{15, 16},
				storesBoth,
			),
			Entry(
				"when the index stamps 15 s straight after 12 s between the writes",
				beforeA,
				[]int{15, 16},
				storesBoth,
			),
			Entry(
				"when the index stamps 13 s first after both writes",
				afterA,
				[]int{13, 14, 15, 16},
				misplacesBoth,
			),
			Entry(
				"when the index stamps 13 s first between the writes",
				beforeA,
				[]int{13, 14, 15, 16},
				misplacesBoth,
			),
			Entry(
				"when the index stamps 13 s first before both writes",
				beforeB,
				[]int{13, 14, 15, 16},
				refusesA,
			),
		)

		It("Should commit a writer of both channels that writes at the next position "+
			"after a writer of the data channel alone, and store the later sample of "+
			"that writer at its own stamp", func(ctx SpecContext) {
			create(ctx)
			c := open(ctx, 11*telem.SecondTS, idx)
			write(ctx, c, []cesium.ChannelKey{idx}, telem.NewSeriesSecondsTSV(11, 12))
			MustSucceed2(c.Commit(ctx, nil))
			keys := []cesium.ChannelKey{data}
			a := open(ctx, 11*telem.SecondTS, data)
			write(ctx, a, keys, telem.NewSeriesV[int64](110, 120))
			MustSucceed2(a.Commit(ctx, nil))
			b := open(ctx, 15*telem.SecondTS, idx, data)
			write(
				ctx,
				b,
				[]cesium.ChannelKey{idx, data},
				telem.NewSeriesSecondsTSV(15),
				telem.NewSeriesV[int64](150),
			)
			MustSucceed2(
				a.Write(ctx, telem.UnaryFrame(data, telem.NewSeriesV[int64](151)), nil),
			)
			MustSucceed2(b.Commit(ctx, nil))
			write(ctx, c, []cesium.ChannelKey{idx}, telem.NewSeriesSecondsTSV(16))
			MustSucceed2(c.Commit(ctx, nil))
			MustSucceed2(a.Commit(ctx, nil))
			samples := []int64{110, 120, 150, 151}
			seconds := map[int]int64{11: 110, 12: 120, 15: 150, 16: 151}
			expectData(ctx, samples, seconds)
			closeWriters()
			expectData(ctx, samples, seconds)
			reopen(ctx)
			expectData(ctx, samples, seconds)
		})

		DescribeTable(
			"Should judge a later write of a writer of the data channel alone, behind "+
				"the sample of a writer that starts at 15 s, from the stamp after its "+
				"last sample",
			func(ctx SpecContext, later []int, misplaced bool) {
				errs := make(chan error, 64)
				create(ctx, cesium.WithErrorHandler(func(err error) { errs <- err }))
				stampOnce := func(seconds ...int) {
					GinkgoHelper()
					ts := make([]telem.TimeStamp, len(seconds))
					for i, s := range seconds {
						ts[i] = telem.TimeStamp(s) * telem.SecondTS
					}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx},
						Clock:    idx,
						Start:    ts[0],
					}))
					MustSucceed2(
						w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeries(ts)), nil),
					)
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close()).To(Succeed())
				}
				stampOnce(11, 12)
				keys := []cesium.ChannelKey{data}
				a := open(ctx, 11*telem.SecondTS, data)
				write(ctx, a, keys, telem.NewSeriesV[int64](111, 112))
				b := open(ctx, 15*telem.SecondTS, data)
				write(ctx, b, keys, telem.NewSeriesV[int64](115))
				Expect(errs).ToNot(Receive())
				write(ctx, a, keys, telem.NewSeriesV[int64](113))
				Expect(errs).To(Receive(MatchError(index.ErrDiscontinuous)))
				stampOnce(later...)
				MustSucceed2(b.Commit(ctx, nil))
				samples := []int64{111, 112, 115}
				seconds := map[int]int64{11: 111, 12: 112, 15: 115}
				if misplaced {
					Expect(a.Commit(ctx, nil)).
						Error().
						To(MatchError(index.ErrDiscontinuous))
				} else {
					MustSucceed2(a.Commit(ctx, nil))
					samples = append(samples, 113)
					seconds[16] = 113
				}
				expectData(ctx, samples, seconds)
				if misplaced {
					closeRefused(a)
				}
				closeWriters()
				expectData(ctx, samples, seconds)
				reopen(ctx)
				expectData(ctx, samples, seconds)
				if !misplaced {
					Expect(errs).ToNot(Receive())
				}
			},
			Entry(
				"when the index stamps 15 s straight after 12 s",
				[]int{15, 16},
				false,
			),
			Entry("when the index stamps 13 s first", []int{13, 14, 15, 16}, true),
		)
	},
)
