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
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// createGroup creates n stored int64 channels of db.
func createGroup(ctx context.Context, db *testDB, n int) channel.Keys {
	GinkgoHelper()
	keys := make(channel.Keys, n)
	for i := range keys {
		keys[i] = channel.Key(db.createStored(ctx, telem.Int64T))
	}
	return keys
}

// openGroups opens a writer of groups as controlConfig configures it, and closes it
// after the spec.
func openGroups(
	ctx context.Context,
	db *testDB,
	name string,
	auth control.Authority,
	groups ...channel.Keys,
) *writer.Writer {
	GinkgoHelper()
	cfg := controlConfig(name, auth, slices.Concat(groups...)...)
	cfg.TimeGroups = groups
	w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
	DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
	return w
}

var _ = Describe("Clocks of many channels", func() {
	const dataCount = 12
	var (
		db *testDB
		// clockA holds dataCount channels, and clockB one. Each is one time group.
		clockA, clockB channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs.NewMem())
		clockA, clockB = createGroup(ctx, db, dataCount), createGroup(ctx, db, 1)
	})
	// frameOf returns a frame with the stamp s on the clock of each group of w and the
	// value s on each of its channels.
	frameOf := func(
		w *writer.Writer,
		s telem.TimeStamp,
		groups ...channel.Keys,
	) frame.Frame {
		var (
			keys   channel.Keys
			series []telem.Series
		)
		for _, group := range groups {
			keys = append(append(keys, w.Clocks()[group[0]]), group...)
			series = append(series, telem.NewSeriesSecondsTSV(s))
			for range group {
				series = append(series, telem.NewSeriesV(int64(s)))
			}
		}
		return frame.NewMulti(keys, series)
	}
	// stored returns the number of samples that a read of key finds.
	stored := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Len()
	}
	commit := func(w *writer.Writer) bool {
		GinkgoHelper()
		_, authorized := MustSucceed2(w.Commit())
		return authorized
	}

	It("Should commit a write that holds each channel of a large clock", func(
		ctx SpecContext,
	) {
		w := openGroups(ctx, db, "w", control.AuthorityAbsolute, clockA, clockB)
		Expect(w.Write(frameOf(w, 10, clockA, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range append(clockA, clockB...) {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should commit a write that holds the channels of a large clock last and in "+
		"reverse", func(ctx SpecContext) {
		w := openGroups(ctx, db, "w", control.AuthorityAbsolute, clockA, clockB)
		fr := frameOf(w, 10, clockA)
		keys := slices.Clone(fr.KeysSlice())
		series := slices.Clone(fr.SeriesSlice())
		slices.Reverse(keys)
		slices.Reverse(series)
		b := frameOf(w, 10, clockB)
		fr = frame.NewMulti(
			append(b.KeysSlice(), keys...),
			append(b.SeriesSlice(), series...),
		)
		Expect(w.Write(fr)).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range append(clockA, clockB...) {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should commit a write that holds no channel of a large clock", func(
		ctx SpecContext,
	) {
		w := openGroups(ctx, db, "w", control.AuthorityAbsolute, clockA, clockB)
		Expect(w.Write(frameOf(w, 10, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		Expect(stored(ctx, clockB[0])).To(Equal(int64(1)))
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should accept an empty write to a large clock", func(ctx SpecContext) {
		w := openGroups(ctx, db, "w", control.AuthorityAbsolute, clockA)
		Expect(w.Write(frame.Frame{})).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should refuse a write of a large clock that another session controls", func(
		ctx SpecContext,
	) {
		holder := openGroups(ctx, db, "holder", 200, clockA)
		low := openGroups(ctx, db, "low", 100, clockA)
		Expect(low.Write(frameOf(low, 10, clockA))).To(BeFalse())
		Expect(holder.Write(frameOf(holder, 11, clockA))).To(BeTrue())
		Expect(commit(holder)).To(BeTrue())
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should write each channel of a large clock except the one that another "+
		"session controls", func(ctx SpecContext) {
		last := clockA[len(clockA)-1]
		auths := make([]control.Authority, len(clockA))
		for i := range auths {
			auths[i] = 50
		}
		auths[len(auths)-1] = 200
		holder := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: control.Subject{Key: "holder", Name: "holder"},
			Keys:           clockA,
			Start:          10 * telem.SecondTS,
			Authorities:    auths,
		}))
		low := openGroups(ctx, db, "low", 100, clockA)
		Expect(low.Write(frameOf(low, 10, clockA))).To(BeFalse())
		commit(low)
		Expect(holder.Close()).To(Succeed())
		for _, key := range clockA[:len(clockA)-1] {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
		Expect(stored(ctx, last)).To(BeZero())
	})
})

var _ = Describe("Relayed frames of several clocks", func() {
	Context("On the pointer log", func() {
		var (
			db     *testDB
			clockA channel.Keys
			clockB channel.Keys
			// clockC has more channels than a masked frame holds, so a writer that
			// leaves out its series returns a compacted frame. Each is a time group.
			clockC channel.Keys
		)
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			clockA = createGroup(ctx, db, 2)
			clockB = createGroup(ctx, db, 2)
			clockC = createGroup(ctx, db, 130)
		})
		// interleaved returns a frame at second 10 whose keys alternate between the
		// first two groups of w, with the value of each channel set to its key.
		interleaved := func(w *writer.Writer) frame.Frame {
			a, b := w.Clocks()[clockA[0]], w.Clocks()[clockB[0]]
			keys := channel.Keys{clockB[0], a, clockA[1], b, clockA[0], clockB[1]}
			series := make([]telem.Series, len(keys))
			for i, key := range keys {
				if key == a || key == b {
					series[i] = telem.NewSeriesSecondsTSV(10)
				} else {
					series[i] = telem.NewSeriesV(int64(key))
				}
			}
			return frame.NewMulti(keys, series)
		}
		relayed := func(ctx SpecContext) frame.Frame {
			GinkgoHelper()
			var res relay.Response
			Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
			return res.Frame
		}

		It("Should relay each series of a write of several clocks in the order "+
			"of the frame", func(ctx SpecContext) {
			w := openGroups(ctx, db, "w", 100, clockA, clockB)
			fr := interleaved(w)
			Expect(w.Write(fr)).To(BeTrue())
			out := relayed(ctx)
			Expect(out.KeysSlice()).To(Equal(fr.KeysSlice()))
			for i, series := range out.SeriesSlice() {
				Expect(series.Data).To(Equal(fr.SeriesSlice()[i].Data))
			}
			Expect(out.Get(clockA[0]).Series[0].TimeRange.Start).
				To(Equal(10 * telem.SecondTS))
		})

		It("Should relay a write of several clocks without the channels of a "+
			"clock that another session controls", func(ctx SpecContext) {
			openGroups(ctx, db, "holder", 200, clockB)
			w := openGroups(ctx, db, "w", 100, clockA, clockB)
			Expect(w.Write(interleaved(w))).To(BeFalse())
			Expect(relayed(ctx).KeysSlice()).To(Equal([]channel.Key{
				w.Clocks()[clockA[0]], clockA[1], clockA[0],
			}))
		})

		It("Should relay a write that holds one of several clocks", func(
			ctx SpecContext,
		) {
			w := openGroups(ctx, db, "w", 100, clockA, clockB)
			keys := append(channel.Keys{w.Clocks()[clockB[0]]}, clockB...)
			fr := frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](1),
				telem.NewSeriesV[int64](2),
			})
			Expect(w.Write(fr)).To(BeTrue())
			Expect(relayed(ctx).KeysSlice()).To(Equal([]channel.Key(keys)))
		})

		// clocksFrame returns a frame at second 10 of each group of w in turn, with the
		// value of each channel set to its key.
		clocksFrame := func(w *writer.Writer, groups ...channel.Keys) frame.Frame {
			var (
				keys   channel.Keys
				series []telem.Series
			)
			for _, group := range groups {
				keys = append(append(keys, w.Clocks()[group[0]]), group...)
				series = append(series, telem.NewSeriesSecondsTSV(10))
				for _, key := range group {
					series = append(series, telem.NewSeriesV(int64(key)))
				}
			}
			return frame.NewMulti(keys, series)
		}
		expectRelayed := func(out, fr frame.Frame, keys channel.Keys) {
			GinkgoHelper()
			Expect(out.KeysSlice()).To(Equal([]channel.Key(keys)))
			for _, key := range keys {
				Expect(out.Get(key).Series).To(HaveLen(1))
				Expect(out.Get(key).Series[0].Data).
					To(Equal(fr.Get(key).Series[0].Data))
			}
		}

		It("Should relay a write of a large clock without the one channel that "+
			"another session controls", func(ctx SpecContext) {
			auths := make([]control.Authority, len(clockC))
			for i := range auths {
				auths[i] = 50
			}
			auths[len(auths)-1] = 200
			holder := MustSucceed(db.svc.Open(
				context.WithoutCancel(ctx),
				writer.Config{
					ControlSubject: control.Subject{Key: "holder", Name: "holder"},
					Keys:           clockC,
					Start:          10 * telem.SecondTS,
					Authorities:    auths,
				},
			))
			DeferCleanup(func() { Expect(holder.Close()).To(Succeed()) })
			w := openGroups(ctx, db, "w", 100, clockB, clockC)
			fr := clocksFrame(w, clockC, clockB)
			Expect(w.Write(fr)).To(BeFalse())
			expectRelayed(
				relayed(ctx),
				fr,
				slices.Concat(
					channel.Keys{w.Clocks()[clockC[0]]}, clockC[:len(clockC)-1],
					channel.Keys{w.Clocks()[clockB[0]]}, clockB,
				),
			)
		})

		It("Should relay the series of a key outside the writer in its place", func(
			ctx SpecContext,
		) {
			w := openGroups(ctx, db, "w", 100, clockA, clockB)
			fr := interleaved(w)
			outside := clockC[1]
			keys := append(channel.Keys{outside}, fr.KeysSlice()...)
			series := append(
				[]telem.Series{telem.NewSeriesV[int64](7)},
				fr.SeriesSlice()...,
			)
			fr = frame.NewMulti(keys, series)
			Expect(w.Write(fr)).To(BeTrue())
			Expect(relayed(ctx).KeysSlice()).To(Equal(fr.KeysSlice()))
		})

		It("Should not relay a series that the written frame leaves out", func(
			ctx SpecContext,
		) {
			w := openGroups(ctx, db, "w", 100, clockA, clockB)
			fr := interleaved(w)
			keys := append(channel.Keys{clockC[1]}, fr.KeysSlice()...)
			series := append(
				[]telem.Series{telem.NewSeriesV[int64](7)},
				fr.SeriesSlice()...,
			)
			masked := frame.NewMulti(keys, series).
				ExcludeKeys(channel.Keys{clockC[1]})
			Expect(w.Write(masked)).To(BeTrue())
			Expect(relayed(ctx).KeysSlice()).To(Equal(fr.KeysSlice()))
		})

		It("Should relay the pieces of a series that a time_of writer writes on two "+
			"runs of stamps", func(ctx SpecContext) {
			source := openGroups(ctx, db, "source", 100, clockA[:1])
			clock := source.Clocks()[clockA[0]]
			for _, stamps := range [][]telem.TimeStamp{{10, 11}, {20, 21}} {
				Expect(source.Write(frame.NewMulti(
					channel.Keys{clock, clockA[0]},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(stamps...),
						telem.NewSeriesV[int64](5, 6),
					},
				))).To(BeTrue())
				relayed(ctx)
				Expect(source.EndDomain(channel.Keys{clock})).To(BeTrue())
			}
			cfg := controlConfig("w", 100, clockA[1])
			cfg.TimeOf = clockA[0]
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			Expect(w.Write(timedFrame(
				w,
				[]telem.TimeStamp{10, 11, 20, 21},
				clockA[1:2],
				telem.NewSeriesV[int64](1, 2, 3, 4),
			))).To(BeTrue())
			out := relayed(ctx)
			Expect(out.KeysSlice()).To(Equal([]channel.Key{
				clockA[1], clock, clockA[1], clock,
			}))
			series := out.SeriesSlice()
			Expect(series[0]).To(MatchSeriesDataV[int64](1, 2))
			Expect(series[1]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)))
			Expect(series[2]).To(MatchSeriesDataV[int64](3, 4))
			Expect(series[3]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(20, 21)))
		})

		It("Should relay a write without a large clock that another session "+
			"controls", func(ctx SpecContext) {
			openGroups(ctx, db, "holder", 200, clockC)
			w := openGroups(ctx, db, "w", 100, clockB, clockC)
			fr := clocksFrame(w, clockC, clockB)
			Expect(w.Write(fr)).To(BeFalse())
			expectRelayed(
				relayed(ctx),
				fr,
				append(channel.Keys{w.Clocks()[clockB[0]]}, clockB...),
			)
		})
	})
})
