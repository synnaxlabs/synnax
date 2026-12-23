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

			Describe(
				"When a channel comes back from a writer of another clock",
				func() {
					// takeBack writes a sample at 10 s with a writer, and one at 20 s
					// with another one that takes data over to a clock of its own. It
					// then gives
					// data back with the function, and returns the first writer.
					type giveBack = func(ctx context.Context, w, other *cesium.Writer)
					takeBack := func(ctx context.Context, back giveBack) *cesium.Writer {
						GinkgoHelper()
						theirs := GenerateChannelKey()
						cfg := config(5 * s)
						cfg.SkipsLate, cfg.Inheriting = true, true
						w := MustSucceed(db.OpenWriter(ctx, cfg))
						mustWrite(ctx, w, at(10*s))
						other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{theirs, data},
							Types: map[cesium.ChannelKey]telem.DataType{
								theirs: telem.TimestampT, data: telem.Int64T,
							},
							Clock:            theirs,
							Start:            5 * s,
							EnableAutoCommit: new(true),
							Inheriting:       true,
						}))
						Expect(db.Takeover(ctx, w, other, data)).To(Succeed())
						mustWrite(ctx, other, telem.MultiFrame(
							[]cesium.ChannelKey{theirs, data},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(
									20,
								),
								telem.NewSeriesV[int64](20),
							},
						))
						back(ctx, w, other)
						return w
					}
					free := func(ctx context.Context, _, other *cesium.Writer) {
						GinkgoHelper()
						Expect(other.Close(ctx)).To(Succeed())
					}
					take := func(ctx context.Context, w, other *cesium.Writer) {
						GinkgoHelper()
						Expect(db.Takeover(ctx, other, w, data)).To(Succeed())
						DeferCleanup(func(ctx SpecContext) {
							Expect(other.Close(ctx)).To(Succeed())
						})
					}
					// expectStored closes w and expects the seconds of the samples of
					// its
					// clock and of data.
					expectStored := func(
						ctx context.Context,
						w *cesium.Writer,
						ours, all []int64,
					) {
						GinkgoHelper()
						Expect(w.Close(ctx)).To(Succeed())
						fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, data))
						var times, values []int64
						for _, series := range fr.Get(clock).Series {
							for _, stamp := range series.Unmarshal[telem.TimeStamp]() {
								times = append(times, int64(stamp/s))
							}
						}
						for _, series := range fr.Get(data).Series {
							values = append(values, series.Unmarshal[int64]()...)
						}
						Expect(times).To(Equal(ours))
						Expect(values).To(Equal(all))
					}

					DescribeTable(
						"Should refuse a late write, and store the next one",
						func(ctx SpecContext, back giveBack, late ...telem.TimeStamp) {
							w := takeBack(ctx, back)
							Expect(w.Write(ctx, at(late...), nil)).Error().
								To(matchLate(late[0], 20*s))
							mustWrite(ctx, w, at(25*s))
							expectStored(ctx, w, []int64{10, 25}, []int64{10, 20, 25})
						},
						Entry("at its stamp, after a close", free, 20*s),
						Entry("on both sides of it, after a close", free, 19*s, 21*s),
						Entry("at its stamp, after a takeover", take, 20*s),
						Entry(
							"on both sides of it, after a takeover",
							take,
							19*s,
							21*s,
						),
					)

					DescribeTable(
						"Should store samples before and after those of the other writer",
						func(ctx SpecContext, back giveBack) {
							w := takeBack(ctx, back)
							mustWrite(ctx, w, at(15*s))
							mustWrite(ctx, w, at(16*s))
							mustWrite(ctx, w, at(25*s))
							expectStored(
								ctx, w,
								[]int64{10, 15, 16, 25},
								[]int64{10, 15, 16, 20, 25},
							)
						},
						Entry("after a close", free),
						Entry("after a takeover", take),
					)
				},
			)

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
