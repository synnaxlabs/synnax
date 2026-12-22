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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer that skips late samples", func() {
	const s = telem.SecondTS
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db          *cesium.DB
				clock, data cesium.ChannelKey
			)
			chs := func() []testutil.Channel {
				return []testutil.Channel{
					{Key: clock, IsIndex: true, DataType: telem.TimestampT},
					{Key: data, Index: clock, DataType: telem.Int64T},
				}
			}
			config := func(start telem.TimeStamp) cesium.WriterConfig {
				return cesium.WriterConfig{
					Channels:         []cesium.ChannelKey{clock, data},
					Types:            testutil.Types(chs()...),
					Clock:            clock,
					Start:            start,
					EnableAutoCommit: new(true),
				}
			}
			at := func(stamps ...telem.TimeStamp) cesium.Frame {
				values := make([]int64, len(stamps))
				for i, stamp := range stamps {
					values[i] = int64(stamp / s)
				}
				return telem.MultiFrame(
					[]cesium.ChannelKey{clock, data},
					[]telem.Series{
						telem.NewSeriesV(stamps...), telem.NewSeriesV(values...),
					},
				)
			}
			// stored returns the stamps that the clock holds, after a check that data
			// holds the value of each.
			stored := func(ctx SpecContext) []telem.TimeStamp {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
				times, samples := fr.Get(clock), fr.Get(data)
				stamps := make([]telem.TimeStamp, 0, times.Len())
				for _, series := range times.Series {
					stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
				}
				values := make([]int64, 0, samples.Len())
				for _, series := range samples.Series {
					values = append(values, series.Unmarshal[int64]()...)
				}
				Expect(values).To(HaveLen(len(stamps)))
				for i, stamp := range stamps {
					Expect(values[i]).To(Equal(int64(stamp / s)))
				}
				return stamps
			}
			matchLate := func(stamp, last telem.TimeStamp) OmegaMatcher {
				return SatisfyAll(
					MatchError(validate.ErrValidation),
					WithTransform(func(err error) cesium.LateError {
						late, _ := errors.AsType[cesium.LateError](err)
						return late
					}, SatisfyAll(
						HaveField("Clock", clock),
						HaveField("Stamp", stamp),
						HaveField("Last", last),
					)),
				)
			}
			// openLive stores a sample at 10 s, and opens a writer from 5 s.
			openLive := func(ctx SpecContext, skips bool) *cesium.Writer {
				GinkgoHelper()
				Expect(write(ctx, db, 10*s, at(10*s), chs()...)).To(Succeed())
				cfg := config(5 * s)
				cfg.SkipsLate = skips
				return MustSucceed(db.OpenWriter(ctx, cfg))
			}

			BeforeEach(func(ctx SpecContext) {
				clock, data = GenerateChannelKey(), GenerateChannelKey()
				db = mustOpenDBOnFS(ctx, openFS())
				DeferCleanup(func() { db = nil })
			})

			DescribeTable("Should refuse a late write, and store the next one",
				func(
					ctx SpecContext,
					before, late []telem.TimeStamp,
					stamp, last telem.TimeStamp,
					want ...telem.TimeStamp,
				) {
					w := openLive(ctx, true)
					for _, stamp := range before {
						mustWrite(ctx, w, at(stamp))
					}
					Expect(w.Write(ctx, at(late...), nil)).Error().
						To(matchLate(stamp, last))
					mustWrite(ctx, w, at(12*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal(append(want, 12*s)))
				},
				Entry("at a stored stamp", nil,
					[]telem.TimeStamp{10 * s}, 10*s, 10*s, 10*s),
				Entry("on both sides of a stored stamp", nil,
					[]telem.TimeStamp{9 * s, 11 * s}, 9*s, 10*s, 10*s),
				Entry("before the last write", []telem.TimeStamp{11 * s},
					[]telem.TimeStamp{8 * s}, 8*s, 11*s, 10*s, 11*s),
				Entry("out of order inside the write", []telem.TimeStamp{11 * s},
					[]telem.TimeStamp{14 * s, 13 * s}, 13*s, 14*s, 10*s, 11*s),
				Entry("at the last write", []telem.TimeStamp{11 * s},
					[]telem.TimeStamp{11 * s}, 11*s, 11*s, 10*s, 11*s),
			)

			It("Should go on after stored samples that it has not passed", func(
				ctx SpecContext,
			) {
				Expect(write(ctx, db, 13*s, at(13*s), chs()...)).To(Succeed())
				w := openLive(ctx, true)
				for _, stamp := range []telem.TimeStamp{8, 9, 11, 12, 14, 15} {
					mustWrite(ctx, w, at(stamp*s))
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
					8 * s, 9 * s, 10 * s, 11 * s, 12 * s, 13 * s, 14 * s, 15 * s,
				}))
			})

			DescribeTable(
				"Should refuse a write that reaches stored data ahead of its stretch",
				func(ctx SpecContext, late ...telem.TimeStamp) {
					w := openLive(ctx, true)
					mustWrite(ctx, w, at(8*s))
					Expect(w.Write(ctx, at(late...), nil)).Error().
						To(matchLate(late[0], 10*s))
					mustWrite(ctx, w, at(9*s))
					mustWrite(ctx, w, at(12*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal(
						[]telem.TimeStamp{8 * s, 9 * s, 10 * s, 12 * s},
					))
				},
				Entry("at its stamp", 10*s),
				Entry("on both sides of it", 9*s, 11*s),
			)

			Describe("SetNewestOnly", func() {
				// openNewest stores samples at 10 s and 13 s, and opens a writer from
				// 5 s that writes only after them.
				openNewest := func(ctx SpecContext) *cesium.Writer {
					GinkgoHelper()
					Expect(write(ctx, db, 13*s, at(13*s), chs()...)).To(Succeed())
					w := openLive(ctx, true)
					w.SetNewestOnly(clock, true)
					return w
				}

				DescribeTable("Should name the newest stored stamp",
					func(ctx SpecContext, late ...telem.TimeStamp) {
						w := openNewest(ctx)
						Expect(w.Write(ctx, at(late...), nil)).Error().
							To(matchLate(late[0], 13*s))
						mustWrite(ctx, w, at(13*s+1, 14*s))
						Expect(w.Close(ctx)).To(Succeed())
						Expect(stored(ctx)).To(Equal(
							[]telem.TimeStamp{10 * s, 13 * s, 13*s + 1, 14 * s},
						))
					},
					Entry("before every stored sample", 8*s),
					Entry("in a gap with room", 11*s, 12*s),
					Entry("at a stored stamp that is not the newest", 10*s),
					Entry("at the newest one", 13*s),
					Entry("on both sides of the newest one", 12*s, 14*s),
				)

				It("Should store in a gap again once it is off", func(ctx SpecContext) {
					w := openNewest(ctx)
					Expect(w.Write(ctx, at(11*s), nil)).Error().
						To(matchLate(11*s, 13*s))
					w.SetNewestOnly(clock, false)
					mustWrite(ctx, w, at(11*s))
					w.SetNewestOnly(clock, true)
					Expect(w.Write(ctx, at(12*s), nil)).Error().
						To(matchLate(12*s, 13*s))
					mustWrite(ctx, w, at(14*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal(
						[]telem.TimeStamp{10 * s, 11 * s, 13 * s, 14 * s},
					))
				})

				It("Should count no deleted sample as stored", func(ctx SpecContext) {
					Expect(write(ctx, db, 13*s, at(13*s), chs()...)).To(Succeed())
					Expect(write(ctx, db, 10*s, at(10*s), chs()...)).To(Succeed())
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data, clock},
						nil,
						(12 * s).Range(20*s),
					)).To(Succeed())
					cfg := config(5 * s)
					cfg.SkipsLate = true
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					w.SetNewestOnly(clock, true)
					Expect(w.Write(ctx, at(9*s), nil)).Error().To(matchLate(9*s, 10*s))
					mustWrite(ctx, w, at(11*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, 11 * s}))
				})

				It("Should name the claim of a bounded writer that comes after", func(
					ctx SpecContext,
				) {
					cfg := config(10 * s)
					cfg.Bounded = true
					replay := MustSucceed(db.OpenWriter(ctx, cfg))
					cfg = config(20 * s)
					cfg.SkipsLate = true
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					w.SetNewestOnly(clock, true)
					Expect(w.Write(ctx, at(9*s), nil)).Error().To(matchLate(9*s, 10*s))
					mustWrite(ctx, w, at(11*s))
					mustWrite(ctx, replay, at(10*s))
					Expect(replay.Close(ctx)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, 11 * s}))
				})

				It("Should name a sample that another writer stored in between", func(
					ctx SpecContext,
				) {
					cfg := config(5 * s)
					cfg.SkipsLate, cfg.Inheriting = true, true
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					w.SetNewestOnly(clock, true)
					mustWrite(ctx, w, at(8*s))
					taker := config(5 * s)
					taker.Inheriting = true
					other := MustSucceed(db.OpenWriter(ctx, taker))
					Expect(db.Handoff(ctx, clock, w, other)).To(Succeed())
					mustWrite(ctx, other, at(10*s))
					Expect(db.Handoff(ctx, clock, other, w)).To(Succeed())
					Expect(other.Close(ctx)).To(Succeed())
					Expect(w.Write(ctx, at(9*s), nil)).Error().To(matchLate(9*s, 10*s))
					mustWrite(ctx, w, at(11*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(
						stored(ctx),
					).To(Equal([]telem.TimeStamp{8 * s, 10 * s, 11 * s}))
				})

				It("Should change nothing for a clock of another writer", func(
					ctx SpecContext,
				) {
					w := openNewest(ctx)
					w.SetNewestOnly(clock, false)
					w.SetNewestOnly(GenerateChannelKey(), true)
					mustWrite(ctx, w, at(11*s))
					Expect(w.Close(ctx)).To(Succeed())
				})
			})

			Describe("Beside a bounded writer", func() {
				open := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
					GinkgoHelper()
					cfg := config(start)
					cfg.SkipsLate = true
					return MustSucceed(db.OpenWriter(ctx, cfg))
				}
				// matchHeld matches the refusal of a claim at stamp.
				matchHeld := func(stamp telem.TimeStamp) types.GomegaMatcher {
					return WithTransform(func(err error) telem.TimeStamp {
						held, _ := errors.AsType[cesium.HeldError](err)
						return held.Reached.Start
					}, Equal(stamp))
				}
				bounded := func(start telem.TimeStamp) cesium.WriterConfig {
					cfg := config(start)
					cfg.Bounded = true
					return cfg
				}

				It("Should keep one out that opens after its first write", func(
					ctx SpecContext,
				) {
					w := open(ctx, 5*s)
					mustWrite(ctx, w, at(8*s))
					mustWrite(ctx, w, at(9*s))
					Expect(db.OpenWriter(ctx, bounded(10*s))).Error().
						To(matchHeld(10 * s))
					mustWrite(ctx, w, at(11*s))
					mustWrite(ctx, w, at(12*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal(
						[]telem.TimeStamp{8 * s, 9 * s, 11 * s, 12 * s},
					))
				})

				It("Should go on past one that opened before its first write", func(
					ctx SpecContext,
				) {
					other := MustSucceed(db.OpenWriter(ctx, bounded(10*s)))
					w := open(ctx, 11*s)
					mustWrite(ctx, w, at(8*s))
					mustWrite(ctx, w, at(9*s))
					Expect(w.Write(ctx, at(10*s), nil)).Error().
						To(matchLate(10*s, 10*s))
					mustWrite(ctx, w, at(11*s))
					mustWrite(ctx, other, at(10*s))
					mustWrite(ctx, w, at(12*s))
					Expect(other.Close(ctx)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
						8 * s, 9 * s, 10 * s, 11 * s, 12 * s,
					}))
				})
			})

			It("Should go on after a sample that another writer stored in between",
				func(ctx SpecContext) {
					cfg := config(5 * s)
					cfg.SkipsLate, cfg.Inheriting = true, true
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					mustWrite(ctx, w, at(8*s))
					taker := config(5 * s)
					taker.Inheriting = true
					other := MustSucceed(db.OpenWriter(ctx, taker))
					Expect(db.Handoff(ctx, clock, w, other)).To(Succeed())
					mustWrite(ctx, other, at(10*s))
					Expect(db.Handoff(ctx, clock, other, w)).To(Succeed())
					Expect(other.Close(ctx)).To(Succeed())
					Expect(w.Write(ctx, at(10*s), nil)).Error().
						To(matchLate(10*s, 10*s))
					mustWrite(ctx, w, at(11*s))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(
						stored(ctx),
					).To(Equal([]telem.TimeStamp{8 * s, 10 * s, 11 * s}))
				})

			It("Should break on samples of a wrong type", func(ctx SpecContext) {
				w := openLive(ctx, true)
				wrong := telem.MultiFrame(
					[]cesium.ChannelKey{clock, data},
					[]telem.Series{
						telem.NewSeriesV(11 * s),
						telem.NewSeriesV[uint8](1),
					},
				)
				Expect(w.Write(ctx, wrong, nil)).Error().
					To(MatchError(validate.ErrValidation))
				Expect(w.Write(ctx, at(12*s), nil)).Error().
					To(MatchError(validate.ErrValidation))
				Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
			})

			DescribeTable("Should break without the option",
				func(ctx SpecContext, stamps ...telem.TimeStamp) {
					w := openLive(ctx, false)
					mustWrite(ctx, w, at(9*s))
					Expect(w.Write(ctx, at(stamps...), nil)).Error().
						To(MatchError(validate.ErrValidation))
					Expect(w.Write(ctx, at(12*s), nil)).Error().
						To(MatchError(validate.ErrValidation))
					Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{9 * s, 10 * s}))
				},
				Entry("on a write before the last one", 8*s),
				Entry("on a write after stored data", 11*s),
			)
		})
	}
})
