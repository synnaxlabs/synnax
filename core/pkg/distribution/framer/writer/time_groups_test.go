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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Time groups", func() {
	var db *testDB
	BeforeEach(func(ctx SpecContext) { db = mustOpenDBOnFS(ctx, fs.NewMem()) })

	data := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		return channel.Key(db.createStored(ctx, telem.Int64T))
	}
	open := func(ctx SpecContext, cfg writer.Config) (*writer.Writer, error) {
		if cfg.ControlSubject.Key == "" {
			cfg.ControlSubject = testSubject
		}
		cfg.EnableAutoCommit = new(false)
		cfg.Sync = new(true)
		return db.svc.Open(context.WithoutCancel(ctx), cfg)
	}
	mustOpen := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(open(ctx, cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	commit := func(w *writer.Writer) {
		GinkgoHelper()
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
	}
	stamps := func(ctx SpecContext, key channel.Key) []telem.TimeStamp {
		GinkgoHelper()
		return db.stamps(ctx, uint32(key))
	}
	count := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Len()
	}
	values := func(n int) telem.Series {
		v := make([]int64, n)
		for i := range v {
			v[i] = int64(i)
		}
		return telem.NewSeries(v)
	}
	frameOf := func(keys channel.Keys, series ...telem.Series) frame.Frame {
		return frame.NewMulti(keys, series)
	}
	// timed returns a frame that holds the seconds s as the time of the first of keys,
	// and a value of each of keys at each of them.
	timed := func(
		w *writer.Writer,
		keys channel.Keys,
		s ...telem.TimeStamp,
	) frame.Frame {
		fr := frame.NewUnary(w.Clocks()[keys[0]], telem.NewSeriesSecondsTSV(s...))
		for _, key := range keys {
			fr = fr.Append(key, values(len(s)))
		}
		return fr
	}
	// text returns format with each %d replaced by the key of a channel.
	text := func(format string, keys ...channel.Key) string {
		args := make([]any, len(keys))
		for i, k := range keys {
			args[i] = uint32(k)
		}
		return fmt.Sprintf(format, args...)
	}

	Describe("Supplied time", func() {
		DescribeTable("Should give each channel of a group the time of the group in "+
			"each writer mode", func(ctx SpecContext, mode writer.Mode) {
			a, b := data(ctx), data(ctx)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{a, b},
				Start:      10 * telem.SecondTS,
				Mode:       mode,
				TimeGroups: []channel.Keys{{a, b}},
			})
			clock := w.Clocks()[a]
			Expect(w.Clocks()[b]).To(Equal(clock))
			ts := telem.NewSeriesSecondsTSV(10, 11)
			Expect(w.Write(frameOf(
				channel.Keys{clock, a, b},
				ts,
				values(2),
				values(2),
			))).To(BeTrue())
			if mode != writer.ModePersistOnly {
				var res relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
				relayed := res.Frame.Get(clock).Series
				Expect(relayed).To(HaveLen(1))
				Expect(relayed[0].Data).To(Equal(ts.Data))
				for _, key := range (channel.Keys{a, b}) {
					Expect(res.Frame.Get(key).Series).To(HaveLen(1))
				}
			}
			if mode == writer.ModeStreamOnly {
				return
			}
			commit(w)
			want := []telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}
			Expect(stamps(ctx, a)).To(Equal(want))
			Expect(stamps(ctx, b)).To(Equal(want))
		},
			Entry("persist and stream", writer.ModePersistStream),
			Entry("persist only", writer.ModePersistOnly),
			Entry("stream only", writer.ModeStreamOnly),
		)

		It("Should keep the times of two groups in one write apart", func(
			ctx SpecContext,
		) {
			a, b := data(ctx), data(ctx)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a}, {b}},
			})
			Expect(w.Clocks()[a]).ToNot(Equal(w.Clocks()[b]))
			Expect(w.Write(frameOf(
				channel.Keys{w.Clocks()[a], w.Clocks()[b], a, b},
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesSecondsTSV(20),
				values(2),
				values(1),
			))).To(BeTrue())
			commit(w)
			Expect(stamps(ctx, a)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS,
			}))
			Expect(stamps(ctx, b)).To(Equal([]telem.TimeStamp{20 * telem.SecondTS}))
		})

		It(
			"Should let a writer that only persists store two groups behind a live writer "+
				"of both",
			func(ctx SpecContext) {
				a, b := data(ctx), data(ctx)
				cfg := writer.Config{
					Keys:       channel.Keys{a, b},
					Start:      20 * telem.SecondTS,
					TimeGroups: []channel.Keys{{a}, {b}},
				}
				// write writes the seconds of each group at its own times.
				write := func(w *writer.Writer, ofA, ofB []telem.TimeStamp) {
					GinkgoHelper()
					Expect(w.Write(frameOf(
						channel.Keys{w.Clocks()[a], w.Clocks()[b], a, b},
						telem.NewSeriesSecondsTSV(ofA...),
						telem.NewSeriesSecondsTSV(ofB...),
						values(len(ofA)),
						values(len(ofB)),
					))).To(BeTrue())
					commit(w)
				}
				live := mustOpen(ctx, cfg)
				write(live, []telem.TimeStamp{20, 21}, []telem.TimeStamp{25})
				cfg.ControlSubject = control.Subject{Key: "fill", Name: "fill"}
				cfg.Start, cfg.Mode = 10*telem.SecondTS, writer.ModePersistOnly
				fill := MustSucceed(open(ctx, cfg))
				write(fill, []telem.TimeStamp{10}, []telem.TimeStamp{11, 12})
				write(live, []telem.TimeStamp{22}, []telem.TimeStamp{26, 27})
				write(fill, []telem.TimeStamp{13, 14}, []telem.TimeStamp{15})
				Expect(fill.Close()).To(Succeed())
				seconds := func(s ...telem.TimeStamp) []telem.TimeStamp {
					return lo.Map(s, func(t telem.TimeStamp, _ int) telem.TimeStamp {
						return t * telem.SecondTS
					})
				}
				Expect(stamps(ctx, a)).To(Equal(seconds(10, 13, 14, 20, 21, 22)))
				Expect(stamps(ctx, b)).To(Equal(seconds(11, 12, 15, 25, 26, 27)))
			},
		)

		It("Should fail a write that holds part of a group, and fail each later write",
			func(ctx SpecContext) {
				a, b := data(ctx), data(ctx)
				w := MustSucceed(open(ctx, writer.Config{
					Keys:       channel.Keys{a, b},
					Start:      10 * telem.SecondTS,
					TimeGroups: []channel.Keys{{a, b}},
				}))
				matchPartial := And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(text(
						"channel <%d>: is in the write: channel <%d>: is not in the "+
							"write. A write holds all or none of the channels of a "+
							"time group.",
						a, b,
					))),
				)
				Expect(w.Write(timed(w, channel.Keys{a}, 10))).Error().To(matchPartial)
				Expect(w.Write(timed(w, channel.Keys{a, b}, 11))).
					Error().To(matchPartial)
				Expect(w.Close()).To(matchPartial)
				Expect(count(ctx, a)).To(BeZero())
				Expect(count(ctx, b)).To(BeZero())
			},
		)

		It("Should count a series with no samples as not in the write", func(
			ctx SpecContext,
		) {
			a, b := data(ctx), data(ctx)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			Expect(w.Write(timed(w, channel.Keys{a}, 10).Append(b, values(0)))).
				Error().To(MatchError(ContainSubstring("is not in the write")))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should count a channel with two series in a write once", func(
			ctx SpecContext,
		) {
			a, b := data(ctx), data(ctx)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			matchPartial := And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"channel <%d>: is in the write: channel <%d>: is not in the "+
						"write. A write holds all or none of the channels of a "+
						"time group.",
					a, b,
				))),
			)
			Expect(w.Write(timed(w, channel.Keys{a}, 10).Append(a, values(1)))).
				Error().To(matchPartial)
			Expect(w.Close()).To(matchPartial)
			Expect(count(ctx, a)).To(BeZero())
		})

		DescribeTable("Should fail a write of a group with no time", func(
			ctx SpecContext,
			groups func(a, b channel.Key) []channel.Keys,
		) {
			a, b := data(ctx), data(ctx)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: groups(a, b),
			}))
			fr := frame.NewUnary(a, values(1))
			if w.Clocks()[a] != w.Clocks()[b] {
				// The time of another group is not the time of this one.
				fr = fr.Extend(timed(w, channel.Keys{b}, 10))
			}
			Expect(w.Write(fr)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					`channel <%d>: has no time in the write. Add "time", or open `+
						`the writer with arrival_timed.`,
					a,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
			Expect(count(ctx, b)).To(BeZero())
		},
			Entry("in a writer with no groups", func(_, _ channel.Key) []channel.Keys {
				return nil
			}),
			Entry(
				"beside a group with its time",
				func(a, b channel.Key) []channel.Keys {
					return []channel.Keys{{a}, {b}}
				},
			),
		)

		It("Should write the channels of a whole group that the writer controls, "+
			"and check a group before control", func(ctx SpecContext) {
			a, b := data(ctx), data(ctx)
			mustOpen(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "holder", Name: "holder"},
				Keys:           channel.Keys{b},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{200},
			})
			w := MustSucceed(open(ctx, writer.Config{
				Keys:        channel.Keys{a, b},
				Start:       10 * telem.SecondTS,
				Authorities: []control.Authority{100},
				TimeGroups:  []channel.Keys{{a, b}},
			}))
			Expect(w.Write(timed(w, channel.Keys{a, b}, 10))).To(BeFalse())
			MustSucceed2(w.Commit())
			Expect(stamps(ctx, a)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			Expect(count(ctx, a)).To(Equal(int64(1)))
			Expect(count(ctx, b)).To(BeZero())
			Expect(w.Write(timed(w, channel.Keys{a}, 11))).Error().
				To(MatchError(ContainSubstring(text(
					"channel <%d>: is in the write: channel <%d>: is not in the write. "+
						"A write holds all or none of the channels of a time group.",
					a,
					b,
				))))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should take a write of some of the channels of a writer that declares no "+
			"groups", func(ctx SpecContext) {
			a, c := data(ctx), data(ctx)
			keys := channel.Keys{a, c}
			w := MustSucceed(open(ctx, writer.Config{
				Keys:  keys,
				Start: 10 * telem.SecondTS,
			}))
			Expect(w.Write(timed(w, channel.Keys{a}, 10))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
			Expect(stamps(ctx, a)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			Expect(count(ctx, c)).To(BeZero())
			grouped := MustSucceed(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "grouped", Name: "grouped"},
				Keys:           keys,
				Start:          20 * telem.SecondTS,
				TimeGroups:     []channel.Keys{{a, c}},
			}))
			Expect(grouped.Write(timed(grouped, channel.Keys{a}, 20))).Error().
				To(MatchError(ContainSubstring("is not in the write")))
			Expect(grouped.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should end the domain of each channel of a group", func(ctx SpecContext) {
			a, b := data(ctx), data(ctx)
			keys := channel.Keys{a, b}
			w := mustOpen(ctx, writer.Config{
				Keys:       keys,
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{keys},
			})
			Expect(w.Write(timed(w, keys, 10, 11))).To(BeTrue())
			commit(w)
			Expect(w.EndDomain(channel.Keys{w.Clocks()[a]})).To(BeTrue())
			Expect(w.Write(timed(w, keys, 20, 21))).To(BeTrue())
			commit(w)
			fill := MustSucceed(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "fill", Name: "fill"},
				Keys:           keys,
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
			}))
			Expect(fill.Write(timed(fill, keys, 12, 13))).To(BeTrue())
			commit(fill)
			Expect(fill.Close()).To(Succeed())
			for _, key := range keys {
				Expect(stamps(ctx, key)).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
					13 * telem.SecondTS, 20 * telem.SecondTS, 21 * telem.SecondTS,
				}))
			}
		})
	})

	Describe("Arrival time", func() {
		It("Should give each channel of a group the same stamps", func(
			ctx SpecContext,
		) {
			a, b := data(ctx), data(ctx)
			w := mustOpen(ctx, writer.Config{
				Keys:         channel.Keys{a, b},
				ArrivalTimed: new(true),
				TimeGroups:   []channel.Keys{{a, b}},
			})
			Expect(w.Write(frameOf(channel.Keys{a, b}, values(3), values(3)))).
				To(BeTrue())
			commit(w)
			first := stamps(ctx, a)
			Expect(first).To(HaveLen(3))
			Expect(stamps(ctx, b)).To(Equal(first))
		})

		It("Should fail a write whose channels of one group differ in length", func(
			ctx SpecContext,
		) {
			a, b := data(ctx), data(ctx)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:         channel.Keys{a, b},
				ArrivalTimed: new(true),
				TimeGroups:   []channel.Keys{{a, b}},
			}))
			Expect(w.Write(frameOf(channel.Keys{a, b}, values(3), values(2)))).
				Error().To(MatchError(validate.ErrValidation))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should fail a write that holds time", func(ctx SpecContext) {
			a := data(ctx)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:         channel.Keys{a},
				ArrivalTimed: new(true),
			}))
			Expect(w.Write(timed(w, channel.Keys{a}, 10))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					`channel <%d>: takes its time on arrival, so a write cannot `+
						`hold "time"`,
					a,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should stamp writes with no time so that the stamps rise", func(
			ctx SpecContext,
		) {
			a := data(ctx)
			w := mustOpen(ctx, writer.Config{
				Keys:         channel.Keys{a},
				ArrivalTimed: new(true),
			})
			Expect(w.Write(frame.NewUnary(a, values(2)))).To(BeTrue())
			Expect(w.Write(frame.NewUnary(a, values(2)))).To(BeTrue())
			commit(w)
			got := stamps(ctx, a)
			Expect(got).To(HaveLen(4))
			for i := 1; i < len(got); i++ {
				Expect(got[i]).To(BeNumerically(">", got[i-1]))
			}
		})
	})

	Describe("Time of", func() {
		var src, a channel.Key
		BeforeEach(func(ctx SpecContext) { src, a = data(ctx), data(ctx) })
		sec := func(s telem.TimeStamp) telem.TimeStamp { return s * telem.SecondTS }
		timeOfSubject := control.Subject{Key: "time-of", Name: "time-of"}
		// stamp writes src at the seconds s through w, and commits them.
		stamp := func(w *writer.Writer, s ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(timed(w, channel.Keys{src}, s...))).To(BeTrue())
			commit(w)
		}
		writeSource := func(ctx SpecContext, s ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{src},
				Start: sec(s[0]),
			}))
			stamp(w, s...)
			Expect(w.Close()).To(Succeed())
		}
		// samples returns a frame for w with the samples v of a at seconds.
		samples := func(
			w *writer.Writer,
			seconds []telem.TimeStamp,
			v ...int64,
		) frame.Frame {
			GinkgoHelper()
			return timedFrame(w, seconds, channel.Keys{a}, telem.NewSeries(v))
		}
		openTimeOf := func(
			ctx SpecContext,
			at telem.TimeStamp,
			mode ...writer.Mode,
		) (*writer.Writer, error) {
			cfg := writer.Config{
				ControlSubject: timeOfSubject,
				Keys:           channel.Keys{a},
				TimeOf:         src,
				Start:          sec(at),
			}
			if len(mode) > 0 {
				cfg.Mode = mode[0]
			}
			return open(ctx, cfg)
		}
		// read returns the series of a.
		read := func(ctx SpecContext) []telem.Series {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(a)))
			return fr.Get(uint32(a)).Series
		}

		DescribeTable("Should store the samples at the stamps of the source, from "+
			"its sample at the start, and skip the stamps of its writer that the "+
			"source has no sample at", func(ctx SpecContext, mode writer.Mode) {
			other := data(ctx)
			both := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{other, src},
				Start: sec(10),
			}))
			Expect(both.Write(timed(both, channel.Keys{other}, 10, 11))).To(BeTrue())
			Expect(both.Write(timed(both, channel.Keys{src}, 12, 13))).To(BeTrue())
			Expect(both.Write(timed(both, channel.Keys{other}, 14, 15))).To(BeTrue())
			Expect(both.Write(timed(both, channel.Keys{src}, 16, 17))).To(BeTrue())
			commit(both)
			Expect(both.Close()).To(Succeed())
			w := MustSucceed(openTimeOf(ctx, 12, mode))
			Expect(w.Write(samples(w, []telem.TimeStamp{12, 13, 16, 17}, 1, 2, 3, 4))).
				To(BeTrue())
			end, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(sec(17) + 1))
			Expect(w.Close()).To(Succeed())
			stored := read(ctx)
			Expect(stored).To(HaveLen(2))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
			Expect(stored[0].TimeRange).To(Equal(sec(12).Range(sec(13) + 1)))
			Expect(stored[1]).To(MatchSeriesDataV[int64](3, 4))
			Expect(stored[1].TimeRange).To(Equal(sec(16).Range(sec(17) + 1)))
		},
			Entry("persisting and streaming", writer.ModePersistStream),
			Entry("persisting only", writer.ModePersistOnly),
		)

		It("Should fail an open whose start is not a sample of the source with an "+
			"error of time_of that names the source", func(ctx SpecContext) {
			writeSource(ctx, 10, 11)
			Expect(openTimeOf(ctx, 20)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(func(err error) bool {
					return errors.Is(err, cesium.ErrNoSampleAtStart)
				}, "is cesium.ErrNoSampleAtStart"),
				WithTransform(func(err error) []string {
					return MustBeOK(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"time_of"})),
				MatchError(ContainSubstring(text(
					"time_of: channel <%d>: has no stored sample at the start. A "+
						"writer with time_of starts at a stored sample of that channel.",
					src,
				))),
				MatchError(Not(ContainSubstring("validation error"))),
			))
		})

		It("Should fail an open before an open writer of the source stores its first "+
			"sample, and open at that sample after it", func(ctx SpecContext) {
			sw := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{src},
				Start: sec(10),
			}))
			Expect(openTimeOf(ctx, 10)).Error().To(MatchError(ContainSubstring(text(
				"channel <%d>: has no stored sample at the start",
				src,
			))))
			Expect(sw.Write(timed(sw, channel.Keys{src}, 10, 11))).To(BeTrue())
			commit(sw)
			w := MustSucceed(openTimeOf(ctx, 10))
			Expect(w.Write(samples(w, []telem.TimeStamp{10, 11}, 1, 2))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
			Expect(sw.Close()).To(Succeed())
			stored := read(ctx)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
			Expect(stored[0].TimeRange).To(Equal(sec(10).Range(sec(11) + 1)))
		})

		DescribeTable(
			"Should refuse a write whose samples have no stamp of the source, "+
				"with an error that names the channel and the source, and store nothing",
			func(
				ctx SpecContext,
				write func(w *writer.Writer) frame.Frame,
				message string,
			) {
				writeSource(ctx, 10, 11, 13)
				w := MustSucceed(openTimeOf(ctx, 10))
				refused := SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(text("channel <%d>", a))),
					MatchError(ContainSubstring(text("channel <%d>", src))),
					MatchError(ContainSubstring(message)),
				)
				Expect(w.Write(write(w))).Error().To(refused)
				Expect(w.Close()).To(refused)
				Expect(read(ctx)).To(BeEmpty())
				Expect(stamps(ctx, src)).
					To(Equal([]telem.TimeStamp{sec(10), sec(11), sec(13)}))
			},
			Entry("with no time", func(*writer.Writer) frame.Frame {
				return frame.NewUnary(a, values(1))
			}, `has no time in the write. Add the "time" of each sample, as you read `+
				"it from the time_of channel"),
			Entry("at a time between two samples", func(w *writer.Writer) frame.Frame {
				return samples(w, []telem.TimeStamp{10, 12}, 1, 2)
			}, "has no stored sample at "+sec(12).String()),
			Entry(
				"at a time after the last sample",
				func(w *writer.Writer) frame.Frame {
					return samples(w, []telem.TimeStamp{13, 14}, 1, 2)
				},
				"has no stored sample at "+sec(14).String(),
			),
		)

		DescribeTable("Should refuse a control handoff of a channel into or out of a "+
			"time_of writer with an error that names the channel and its source, and "+
			"keep the channel and its committed samples with its holder", func(ctx SpecContext, intoTimeOf bool) {
			writeSource(ctx, 10, 11, 12, 13)
			plain := writer.Config{
				ControlSubject: control.Subject{Key: "plain", Name: "plain"},
				Keys:           channel.Keys{a},
				Start:          sec(14),
				Authorities:    []control.Authority{100},
			}
			timeOf := writer.Config{
				ControlSubject: timeOfSubject,
				Keys:           channel.Keys{a},
				TimeOf:         src,
				Start:          sec(10),
				Authorities:    []control.Authority{100},
			}
			holderCfg, takerCfg := plain, timeOf
			if !intoTimeOf {
				holderCfg, takerCfg = timeOf, plain
			}
			holder := MustSucceed(open(ctx, holderCfg))
			holderWrite := func(n int64) {
				GinkgoHelper()
				if intoTimeOf {
					Expect(holder.Write(
						timed(holder, channel.Keys{a}, telem.TimeStamp(13+n)),
					)).To(BeTrue())
				} else {
					Expect(holder.Write(
						timed(holder, channel.Keys{a}, telem.TimeStamp(9+n)),
					)).To(BeTrue())
				}
				commit(holder)
			}
			holderWrite(1)
			takerCfg.Authorities = []control.Authority{200}
			taker := MustSucceed(open(ctx, takerCfg))
			var fr frame.Frame
			if intoTimeOf {
				fr = timed(taker, channel.Keys{a}, 10)
			} else {
				fr = timed(taker, channel.Keys{a}, 20)
			}
			refused := SatisfyAll(
				MatchError(errors.ErrUnsupported),
				MatchError(ContainSubstring(
					"a takeover moves no key into or out of a group with a source",
				)),
				MatchError(ContainSubstring(text("channel <%d>", a))),
				MatchError(ContainSubstring(text("source <%d>", src))),
			)
			Expect(taker.Write(fr)).Error().To(refused)
			Expect(taker.Close()).To(refused)
			holderWrite(2)
			Expect(holder.Close()).To(Succeed())
			// The takeover loses no sample that a commit stored before or after it.
			want := []telem.TimeStamp{sec(10), sec(11)}
			if intoTimeOf {
				want = []telem.TimeStamp{sec(14), sec(15)}
			}
			Expect(stamps(ctx, a)).To(Equal(want))
		},
			Entry("into a time_of writer", true),
			Entry("out of a time_of writer", false),
		)

		It("Should refuse a write after a delete of the source, and keep the samples "+
			"that a commit stored before it", func(ctx SpecContext) {
			writeSource(ctx, 10, 11, 12)
			w := MustSucceed(openTimeOf(ctx, 10))
			Expect(w.Write(samples(w, []telem.TimeStamp{10}, 1))).To(BeTrue())
			commit(w)
			Expect(db.Delete([]cesium.ChannelKey{uint32(src)})).To(Succeed())
			refused := SatisfyAll(
				MatchError(
					ContainSubstring("has no stored sample at "+sec(11).String()),
				),
				MatchError(ContainSubstring(text("channel <%d>", src))),
			)
			Expect(w.Write(samples(w, []telem.TimeStamp{11}, 2))).Error().To(refused)
			Expect(w.Close()).To(refused)
			stored := read(ctx)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1))
		})
	})

	Describe("Open", func() {
		var a, b, v channel.Key
		BeforeEach(func(ctx SpecContext) {
			a, b = data(ctx), data(ctx)
			v = channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(v),
				Virtual:  true,
				DataType: telem.Float32T,
			})).To(Succeed())
		})

		DescribeTable(
			"Should fail an open whose time does not fit its channels",
			func(ctx SpecContext, cfg func() writer.Config, path, msg string) {
				c := cfg()
				if c.Start.IsZero() && c.TimeOf == 0 {
					c.Start = 10 * telem.SecondTS
				}
				Expect(open(ctx, c)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path+": ")),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("an empty group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a},
					TimeGroups: []channel.Keys{{a}, {}},
				}
			}, "time_groups.1", "time group 1 has no channels"),
			Entry("a channel twice in one group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a},
					TimeGroups: []channel.Keys{{a, a}},
				}
			}, "time_groups.0", "is twice in time group 0"),
			Entry("a channel in two groups", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a, b},
					TimeGroups: []channel.Keys{{a, b}, {b}},
				}
			}, "time_groups.1", "is in two time groups"),
			Entry("a group channel the writer does not open", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a},
					TimeGroups: []channel.Keys{{a, b}},
				}
			}, "time_groups.0", "is in a time group, but the writer does not open it"),
			Entry("arrival_timed with time_of", func() writer.Config {
				return writer.Config{
					Keys:         channel.Keys{a},
					ArrivalTimed: new(true),
					TimeOf:       b,
					Start:        10 * telem.SecondTS,
				}
			}, "time_of", "a writer takes one kind of time"),
			Entry("time_of with groups", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a},
					TimeOf:     b,
					Start:      10 * telem.SecondTS,
					TimeGroups: []channel.Keys{{a}},
				}
			}, "time_of", "a writer takes one kind of time"),
			Entry("time_of with no start", func() writer.Config {
				return writer.Config{Keys: channel.Keys{a}, TimeOf: b}
			}, "time_of", "a writer with time_of needs a start"),
			Entry("a time_of source the writer writes", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a, b},
					TimeOf: b,
					Start:  10 * telem.SecondTS,
				}
			}, "time_of", "times itself, so it cannot be the time_of source"),
			Entry("a virtual channel in a group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a, v},
					TimeGroups: []channel.Keys{{a}, {v}},
				}
			}, "time_groups.1", "is virtual and has no stored time"),
			Entry("a stored channel in no group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a, b},
					TimeGroups: []channel.Keys{{a}},
				}
			}, "time_groups", "is in no time group"),
			Entry("arrival_timed with no stored channel", func() writer.Config {
				return writer.Config{Keys: channel.Keys{v}, ArrivalTimed: new(true)}
			}, "arrival_timed", "no channel of the writer has stored time"),
			Entry("a virtual source of time_of", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a},
					TimeOf: v,
					Start:  10 * telem.SecondTS,
				}
			}, "time_of", "is the time_of source, and has no stored time"),
			Entry("a time_of writer that only streams", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a},
					TimeOf: b,
					Start:  10 * telem.SecondTS,
					Mode:   writer.ModeStreamOnly,
				}
			}, "time_of", "cannot only stream"),
		)

		It("Should return one clock per group, in the order of the groups", func() {
			cfg := writer.Config{TimeGroups: []channel.Keys{{b}, {a}}}
			Expect(cfg.GroupClocks(writer.PickedClocks{a: 7, b: 9})).
				To(Equal(channel.Keys{9, 7}))
		})
	})
})
