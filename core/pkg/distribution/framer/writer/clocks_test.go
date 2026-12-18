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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clocks of many channels", func() {
	const dataCount = 12
	var (
		db *testDB
		// clockA is an index and dataCount data channels of it, the index first.
		clockA channel.Keys
		// clockB is an index and one data channel of it.
		clockB channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		newClock := func(data int) channel.Keys {
			idx := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
			keys := make(channel.Keys, 0, 1+data)
			keys = append(keys, idx)
			for range data {
				key := channel.Key(GenerateChannelKey())
				Expect(db.CreateChannel(ctx, dataChannel(key, idx))).To(Succeed())
				keys = append(keys, key)
			}
			return keys
		}
		clockA, clockB = newClock(dataCount), newClock(1)
	})
	open := func(
		ctx SpecContext,
		name string,
		keys channel.Keys,
		auth control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      []control.Authority{auth},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// frameOf returns a frame with the stamp s on the index of each clock and the value
	// s on each of its data channels.
	frameOf := func(s telem.TimeStamp, clocks ...channel.Keys) frame.Frame {
		var (
			keys   channel.Keys
			series []telem.Series
		)
		for _, c := range clocks {
			keys = append(keys, c...)
			series = append(series, telem.NewSeriesSecondsTSV(s))
			for range c[1:] {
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
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		Expect(w.Write(frameOf(10, clockA, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range append(clockA, clockB...) {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
	})

	It("Should commit a write that holds the channels of a large clock last and in "+
		"reverse", func(ctx SpecContext) {
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		fr := frameOf(10, clockA)
		keys := slices.Clone(fr.KeysSlice())
		series := slices.Clone(fr.SeriesSlice())
		slices.Reverse(keys)
		slices.Reverse(series)
		b := frameOf(10, clockB)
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
		w := open(ctx, "w", append(clockA, clockB...), control.AuthorityAbsolute)
		Expect(w.Write(frameOf(10, clockB))).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		Expect(stored(ctx, clockB[1])).To(Equal(int64(1)))
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should accept an empty write to a large clock", func(ctx SpecContext) {
		w := open(ctx, "w", clockA, control.AuthorityAbsolute)
		Expect(w.Write(frame.Frame{})).To(BeTrue())
		Expect(commit(w)).To(BeTrue())
		for _, key := range clockA {
			Expect(stored(ctx, key)).To(BeZero())
		}
	})

	It("Should refuse a write of a large clock that another session controls", func(
		ctx SpecContext,
	) {
		holder := open(ctx, "holder", clockA, 200)
		low := open(ctx, "low", clockA, 100)
		Expect(low.Write(frameOf(10, clockA))).To(BeFalse())
		Expect(holder.Write(frameOf(11, clockA))).To(BeTrue())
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
		low := open(ctx, "low", clockA, 100)
		Expect(low.Write(frameOf(10, clockA))).To(BeFalse())
		commit(low)
		Expect(holder.Close()).To(Succeed())
		for _, key := range clockA[:len(clockA)-1] {
			Expect(stored(ctx, key)).To(Equal(int64(1)))
		}
		Expect(stored(ctx, last)).To(BeZero())
	})
})

var _ = Describe("Relayed frames of several clocks", func() {
	for _, pointerLog := range []bool{false, true} {
		layout := "the old layout"
		if pointerLog {
			layout = "the pointer log"
		}
		Context("On "+layout, func() {
			var (
				db     *testDB
				clockA channel.Keys
				clockB channel.Keys
				// clockC has more channels than a masked frame holds, so a writer that
				// leaves out its series returns a compacted frame.
				clockC channel.Keys
			)
			BeforeEach(func(ctx SpecContext) {
				db = openTestDB(ctx, fs.NewMem(), pointerLog, alamos.Instrumentation{})
				newClock := func(data int) channel.Keys {
					idx := channel.Key(GenerateChannelKey())
					Expect(db.CreateChannel(ctx, indexChannel(idx))).To(Succeed())
					keys := make(channel.Keys, 0, 1+data)
					keys = append(keys, idx)
					for range data {
						key := channel.Key(GenerateChannelKey())
						Expect(db.CreateChannel(ctx, dataChannel(key, idx))).
							To(Succeed())
						keys = append(keys, key)
					}
					return keys
				}
				clockA, clockB, clockC = newClock(2), newClock(2), newClock(130)
			})
			open := func(
				ctx SpecContext,
				name string,
				keys channel.Keys,
				auth control.Authority,
			) *writer.Writer {
				GinkgoHelper()
				w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{auth},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				return w
			}
			// interleaved returns a frame at the stamp s whose keys alternate between
			// the clocks, with the value of each data channel set to its key.
			interleaved := func(s telem.TimeStamp) frame.Frame {
				keys := channel.Keys{
					clockB[1], clockA[0], clockA[2], clockB[0], clockA[1], clockB[2],
				}
				series := make([]telem.Series, len(keys))
				for i, key := range keys {
					if key == clockA[0] || key == clockB[0] {
						series[i] = telem.NewSeriesSecondsTSV(s)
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
				w := open(ctx, "w", append(clockA, clockB...), 100)
				fr := interleaved(10)
				Expect(w.Write(fr)).To(BeTrue())
				out := relayed(ctx)
				Expect(out.KeysSlice()).To(Equal(fr.KeysSlice()))
				for i, series := range out.SeriesSlice() {
					Expect(series.Data).To(Equal(fr.SeriesSlice()[i].Data))
				}
				Expect(out.Get(clockA[1]).Series[0].TimeRange.Start).
					To(Equal(10 * telem.SecondTS))
			})

			It("Should relay a write of several clocks without the channels of a "+
				"clock that another session controls", func(ctx SpecContext) {
				open(ctx, "holder", clockB, 200)
				w := open(ctx, "w", append(clockA, clockB...), 100)
				Expect(w.Write(interleaved(10))).To(BeFalse())
				Expect(relayed(ctx).KeysSlice()).To(Equal([]channel.Key{
					clockA[0], clockA[2], clockA[1],
				}))
			})

			It("Should relay a write that holds one of several clocks", func(
				ctx SpecContext,
			) {
				w := open(ctx, "w", append(clockA, clockB...), 100)
				fr := frame.NewMulti(clockB, []telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
					telem.NewSeriesV[int64](2),
				})
				Expect(w.Write(fr)).To(BeTrue())
				Expect(relayed(ctx).KeysSlice()).To(Equal([]channel.Key(clockB)))
			})

			// clocksFrame returns a frame at the stamp s of each clock in turn, with
			// the value of each data channel set to its key.
			clocksFrame := func(s telem.TimeStamp, clocks ...channel.Keys) frame.Frame {
				var (
					keys   channel.Keys
					series []telem.Series
				)
				for _, c := range clocks {
					keys = append(keys, c...)
					series = append(series, telem.NewSeriesSecondsTSV(s))
					for _, key := range c[1:] {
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
				w := open(ctx, "w", append(clockB, clockC...), 100)
				fr := clocksFrame(10, clockC, clockB)
				Expect(w.Write(fr)).To(BeFalse())
				expectRelayed(
					relayed(ctx),
					fr,
					append(slices.Clone(clockC[:len(clockC)-1]), clockB...),
				)
			})

			It("Should relay the series of a key outside the writer in its place", func(
				ctx SpecContext,
			) {
				w := open(ctx, "w", append(clockA, clockB...), 100)
				fr := interleaved(10)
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
				w := open(ctx, "w", append(clockA, clockB...), 100)
				fr := interleaved(10)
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

			if pointerLog {
				It("Should relay the pieces of a series on two runs of stamps after "+
					"the series of the other clocks", func(ctx SpecContext) {
					for _, stamps := range [][]telem.TimeStamp{{10, 11}, {20, 21}} {
						Expect(db.Write(ctx, stamps[0]*telem.SecondTS, telem.UnaryFrame(
							uint32(clockA[0]),
							telem.NewSeriesSecondsTSV(stamps...),
						))).To(Succeed())
					}
					w := open(ctx, "w", append(clockA[1:2], clockB...), 100)
					fr := frame.NewMulti(
						append(channel.Keys{clockA[1]}, clockB...),
						[]telem.Series{
							telem.NewSeriesV[int64](1, 2, 3, 4),
							telem.NewSeriesSecondsTSV(10, 11, 12, 13),
							telem.NewSeriesV[int64](4, 5, 6, 7),
							telem.NewSeriesV[int64](7, 8, 9, 10),
						},
					)
					Expect(w.Write(fr)).To(BeTrue())
					out := relayed(ctx)
					Expect(out.KeysSlice()).To(Equal([]channel.Key{
						clockA[1], clockB[0], clockB[1], clockB[2], clockA[1],
					}))
					Expect(out.SeriesSlice()[0].Len()).To(Equal(int64(2)))
					Expect(out.SeriesSlice()[4].Len()).To(Equal(int64(2)))
				})
			}

			It("Should relay a write without a large clock that another session "+
				"controls", func(ctx SpecContext) {
				open(ctx, "holder", clockC, 200)
				w := open(ctx, "w", append(clockB, clockC...), 100)
				fr := clocksFrame(10, clockC, clockB)
				Expect(w.Write(fr)).To(BeFalse())
				expectRelayed(relayed(ctx), fr, clockB)
			})
		})
	}
})
