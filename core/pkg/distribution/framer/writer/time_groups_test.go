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
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Time groups", func() {
	var db *testDB
	BeforeEach(func(ctx SpecContext) { db = mustOpenLogDBOnFS(ctx, fs.NewMem()) })

	index := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		return channel.Key(key)
	}
	data := func(ctx SpecContext, idx channel.Key) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			Index:    uint32(idx),
			DataType: telem.Int64T,
		})).To(Succeed())
		return channel.Key(key)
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
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Series[0].Unmarshal[telem.TimeStamp]()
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
	// text returns format with each %d replaced by the key of a channel.
	text := func(format string, keys ...channel.Key) string {
		args := make([]any, len(keys))
		for i, k := range keys {
			args[i] = uint32(k)
		}
		return fmt.Sprintf(format, args...)
	}

	Describe("Supplied time", func() {
		It("Should copy the time of a group under each index of the group", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			})
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(10, 11),
				values(2),
				values(2),
			))).To(BeTrue())
			commit(w)
			want := []telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}
			Expect(stamps(ctx, i1)).To(Equal(want))
			Expect(stamps(ctx, i2)).To(Equal(want))
			Expect(count(ctx, b)).To(Equal(int64(2)))
		})

		DescribeTable("Should copy the time of a group in each writer mode", func(
			ctx SpecContext,
			mode writer.Mode,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				Mode:       mode,
				TimeGroups: []channel.Keys{{a, b}},
			})
			ts := telem.NewSeriesSecondsTSV(10, 11)
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				ts,
				values(2),
				values(2),
			))).To(BeTrue())
			if mode != writer.ModePersistOnly {
				var res relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
				copied := res.Frame.Get(i2).Series
				Expect(copied).To(HaveLen(1))
				Expect(copied[0].Data).To(Equal(ts.Data))
				Expect(copied[0].Clock).To(Equal(uint32(i2)))
			}
			if mode == writer.ModeStreamOnly {
				return
			}
			commit(w)
			want := []telem.TimeStamp{10 * telem.SecondTS, 11 * telem.SecondTS}
			Expect(stamps(ctx, i1)).To(Equal(want))
			Expect(stamps(ctx, i2)).To(Equal(want))
		},
			Entry("persist and stream", writer.ModePersistStream),
			Entry("persist only", writer.ModePersistOnly),
			Entry("stream only", writer.ModeStreamOnly),
		)

		It("Should fail a write that holds part of a group over two indexes, and "+
			"fail each later write", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			partial := frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(10),
				values(1),
			)
			matchPartial := And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"channel <%d>: is in the write: channel <%d>: is not in the "+
						"write. A write holds all or none of the channels of a "+
						"time group",
					a, b,
				))),
			)
			Expect(w.Write(partial)).Error().To(matchPartial)
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(11),
				values(1),
				values(1),
			))).Error().To(matchPartial)
			Expect(w.Close()).To(matchPartial)
			Expect(count(ctx, i2)).To(BeZero())
		})

		It("Should count a series with no samples as not in the write", func(
			ctx SpecContext,
		) {
			i1 := index(ctx)
			a, b := data(ctx, i1), data(ctx, i1)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(0),
			))).Error().To(MatchError(ContainSubstring("is not in the write")))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should count a channel with two series in a write once", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			matchPartial := And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"channel <%d>: is in the write: channel <%d>: is not in the "+
						"write. A write holds all or none of the channels of a "+
						"time group",
					a, b,
				))),
			)
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, a},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
			))).Error().To(matchPartial)
			Expect(w.Close()).To(matchPartial)
			Expect(count(ctx, i2)).To(BeZero())
		})

		It("Should fail a write of one group of a set that shares an index with "+
			"another group, naming the shared index", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b, c := data(ctx, i1), data(ctx, i2), data(ctx, i2)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b, c},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}, {c}},
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
			))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"channel <%d>: is in the write: channel <%d>: is not in the "+
						"write, and has the same index channel: channel <%d>: is "+
						"the index channel of both, so a write holds both or "+
						"neither",
					b, c, i2,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should take a write of a chain of groups as one set, and fail a write "+
			"of its first group alone", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b, c, d := data(ctx, i1), data(ctx, i1), data(ctx, i2), data(ctx, i2)
			cfg := writer.Config{
				Keys:       channel.Keys{i1, a, b, c, d},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a}, {b, c}, {d}},
			}
			w := MustSucceed(open(ctx, cfg))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b, c, d},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
				values(1),
				values(1),
			))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
			Expect(stamps(ctx, i2)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))

			cfg.Start = 20 * telem.SecondTS
			cfg.ControlSubject = control.Subject{Key: "alone", Name: "alone"}
			alone := MustSucceed(open(ctx, cfg))
			Expect(alone.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(20),
				values(1),
			))).Error().To(MatchError(ContainSubstring(text(
				"channel <%d>: is in the write: channel <%d>: is not in the write, "+
					"and has the same index channel: channel <%d>: is the index "+
					"channel of both",
				a, b, i1,
			))))
			Expect(alone.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should fail a write of a group with no time", func(ctx SpecContext) {
			i1 := index(ctx)
			a := data(ctx, i1)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, a},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a}},
			}))
			Expect(w.Write(frame.NewUnary(a, values(1)))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					`channel <%d>: has no time in the write. Add "time", or open `+
						`the writer with arrival_timed or time_of`,
					a,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should fail a write that holds the time of a group under an index that "+
			"is not its clock", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:       channel.Keys{i1, i2, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, i2, a, b},
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
			))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"channel <%d>: is not the time of this group. Write its time once",
					i2,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should keep an index in keys that also times a declared group as the "+
			"clock of the group, with its own authority", func(ctx SpecContext) {
			i1 := index(ctx)
			a := data(ctx, i1)
			w := mustOpen(ctx, writer.Config{
				Keys:        channel.Keys{i1, a},
				Start:       10 * telem.SecondTS,
				Authorities: []control.Authority{200, 100},
				TimeGroups:  []channel.Keys{{a}},
			})
			Expect(w.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(10),
				values(1),
			))).To(BeTrue())
			commit(w)
			Expect(stamps(ctx, i1)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			// The index keeps the authority that Keys gave it, above that of its
			// group, so a writer between the two does not take it.
			other := mustOpen(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "other", Name: "other"},
				Keys:           channel.Keys{i1},
				Start:          20 * telem.SecondTS,
				Authorities:    []control.Authority{150},
			})
			Expect(other.Write(frame.NewUnary(i1, telem.NewSeriesSecondsTSV(20)))).
				To(BeFalse())
		})

		It("Should write the channels of a whole group that the writer controls, "+
			"and check a group before control", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			mustOpen(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "holder", Name: "holder"},
				Keys:           channel.Keys{i2, b},
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{200},
			})
			w := MustSucceed(open(ctx, writer.Config{
				Keys:        channel.Keys{i1, a, b},
				Start:       10 * telem.SecondTS,
				Authorities: []control.Authority{100},
				TimeGroups:  []channel.Keys{{a, b}},
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
			))).To(BeFalse())
			MustSucceed2(w.Commit())
			Expect(stamps(ctx, i1)).To(Equal([]telem.TimeStamp{10 * telem.SecondTS}))
			Expect(count(ctx, a)).To(Equal(int64(1)))
			Expect(count(ctx, b)).To(BeZero())
			Expect(w.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(11),
				values(1),
			))).Error().To(MatchError(ContainSubstring(text(
				"channel <%d>: is in the write: channel <%d>: is not in the write. "+
					"A write holds all or none of the channels of a time group",
				a, b,
			))))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should keep the behavior of a writer that declares no groups", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, c := data(ctx, i1), data(ctx, i2)
			keys := channel.Keys{i1, i2, a, c}
			w := MustSucceed(open(ctx, writer.Config{
				Keys:  keys,
				Start: 10 * telem.SecondTS,
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(10),
				values(1),
			))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
			grouped := MustSucceed(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "grouped", Name: "grouped"},
				Keys:           keys,
				Start:          20 * telem.SecondTS,
				TimeGroups:     []channel.Keys{{a, c}},
			}))
			Expect(grouped.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(20),
				values(1),
			))).Error().To(MatchError(ContainSubstring("is not in the write")))
			Expect(grouped.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should move every index of a set on a change of authority of one of "+
			"its channels", func(ctx SpecContext) {
			i1, i2 := index(ctx), index(ctx)
			a, b, c := data(ctx, i1), data(ctx, i2), data(ctx, i2)
			w := mustOpen(ctx, writer.Config{
				Keys:        channel.Keys{i1, a, b},
				Start:       10 * telem.SecondTS,
				Authorities: []control.Authority{10},
				TimeGroups:  []channel.Keys{{a, b}},
			})
			Expect(w.Write(frameOf(
				channel.Keys{i1, a, b},
				telem.NewSeriesSecondsTSV(10),
				values(1),
				values(1),
			))).To(BeTrue())
			other := mustOpen(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "other", Name: "other"},
				Keys:           channel.Keys{i2, c},
				Start:          20 * telem.SecondTS,
				Authorities:    []control.Authority{20},
			})
			Expect(other.Write(frameOf(
				channel.Keys{i2, c},
				telem.NewSeriesSecondsTSV(20),
				values(1),
			))).To(BeTrue())
			Expect(w.SetAuthority(writer.Config{
				Keys:        channel.Keys{a},
				Authorities: []control.Authority{30},
			})).To(Succeed())
			Expect(other.Write(frameOf(
				channel.Keys{i2, c},
				telem.NewSeriesSecondsTSV(21),
				values(1),
			))).To(BeFalse())
		})

		It("Should end the domain of each index of the set of an index", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{i1, a, b},
				Start:      10 * telem.SecondTS,
				TimeGroups: []channel.Keys{{a, b}},
			})
			write := func(s ...telem.TimeStamp) {
				GinkgoHelper()
				Expect(w.Write(frameOf(
					channel.Keys{i1, a, b},
					telem.NewSeriesSecondsTSV(s...),
					values(len(s)),
					values(len(s)),
				))).To(BeTrue())
			}
			write(10, 11)
			commit(w)
			Expect(w.EndDomain(channel.Keys{i1})).To(BeTrue())
			write(20, 21)
			commit(w)
			fill := MustSucceed(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "fill", Name: "fill"},
				Keys:           channel.Keys{i2, b},
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
			}))
			Expect(fill.Write(frameOf(
				channel.Keys{i2, b},
				telem.NewSeriesSecondsTSV(12, 13),
				values(2),
			))).To(BeTrue())
			commit(fill)
			Expect(fill.Close()).To(Succeed())
			Expect(count(ctx, i2)).To(Equal(int64(6)))
		})
	})

	Describe("Arrival time", func() {
		It("Should stamp each index of a group with the same stamps", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
			w := mustOpen(ctx, writer.Config{
				Keys:         channel.Keys{a, b},
				ArrivalTimed: new(true),
				TimeGroups:   []channel.Keys{{a, b}},
			})
			Expect(w.Write(frameOf(channel.Keys{a, b}, values(3), values(3)))).
				To(BeTrue())
			commit(w)
			first := stamps(ctx, i1)
			Expect(first).To(HaveLen(3))
			Expect(stamps(ctx, i2)).To(Equal(first))
		})

		It("Should fail a write whose channels of one group differ in length", func(
			ctx SpecContext,
		) {
			i1, i2 := index(ctx), index(ctx)
			a, b := data(ctx, i1), data(ctx, i2)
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
			i1 := index(ctx)
			a := data(ctx, i1)
			w := MustSucceed(open(ctx, writer.Config{
				Keys:         channel.Keys{i1, a},
				ArrivalTimed: new(true),
			}))
			Expect(w.Write(frameOf(
				channel.Keys{i1, a},
				telem.NewSeriesSecondsTSV(10),
				values(1),
			))).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					`channel <%d>: is time, and the writer takes its time on `+
						`arrival, so a write cannot hold "time"`,
					i1,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should stamp writes with no time so that the stamps rise", func(
			ctx SpecContext,
		) {
			i1 := index(ctx)
			a := data(ctx, i1)
			w := mustOpen(ctx, writer.Config{
				Keys:         channel.Keys{a},
				ArrivalTimed: new(true),
			})
			Expect(w.Write(frame.NewUnary(a, values(2)))).To(BeTrue())
			Expect(w.Write(frame.NewUnary(a, values(2)))).To(BeTrue())
			commit(w)
			got := stamps(ctx, i1)
			Expect(got).To(HaveLen(4))
			for i := 1; i < len(got); i++ {
				Expect(got[i]).To(BeNumerically(">", got[i-1]))
			}
		})
	})

	Describe("Time of", func() {
		var idx, src, a channel.Key
		BeforeEach(func(ctx SpecContext) {
			idx = index(ctx)
			src, a = data(ctx, idx), data(ctx, idx)
		})
		sec := func(s telem.TimeStamp) telem.TimeStamp { return s * telem.SecondTS }
		timeOfSubject := control.Subject{Key: "time-of", Name: "time-of"}
		// stamp writes src at the seconds s through w, a writer of idx and src, and
		// commits them.
		stamp := func(w *writer.Writer, s ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(frameOf(
				channel.Keys{idx, src},
				telem.NewSeriesSecondsTSV(s...),
				values(len(s)),
			))).To(BeTrue())
			commit(w)
		}
		// writeOn writes ch at the seconds s under idx in one writer.
		writeOn := func(ctx SpecContext, ch channel.Key, s ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{idx, ch},
				Start: sec(s[0]),
			}))
			Expect(w.Write(frameOf(
				channel.Keys{idx, ch},
				telem.NewSeriesSecondsTSV(s...),
				values(len(s)),
			))).To(BeTrue())
			commit(w)
			Expect(w.Close()).To(Succeed())
		}
		writeSource := func(ctx SpecContext, s ...telem.TimeStamp) {
			GinkgoHelper()
			writeOn(ctx, src, s...)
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
			"its sample at the start, and skip the stamps of the index that the "+
			"source has no sample at", func(ctx SpecContext, mode writer.Mode) {
			other := data(ctx, idx)
			writeOn(ctx, other, 10, 11)
			writeSource(ctx, 12, 13)
			writeOn(ctx, other, 14, 15)
			writeSource(ctx, 16, 17)
			w := MustSucceed(openTimeOf(ctx, 12, mode))
			Expect(w.Write(frame.NewUnary(a, telem.NewSeriesV[int64](1, 2, 3, 4)))).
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
					return MustBeOk(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"time_of"})),
				MatchError(ContainSubstring(text(
					"time_of: channel <%d>: has no sample at the start. A writer "+
						"with time_of starts at a sample of that channel",
					src,
				))),
			))
		})

		DescribeTable("Should fail a write that holds time with an error that names "+
			"the index, and store nothing", func(ctx SpecContext, withData bool) {
			writeSource(ctx, 10, 11)
			w := MustSucceed(openTimeOf(ctx, 10))
			fr := frame.NewUnary(idx, telem.NewSeriesSecondsTSV(10))
			if withData {
				fr = fr.Append(a, values(1))
			}
			Expect(w.Write(fr)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					`channel <%d>: is time, and the writer takes its time from its `+
						`time_of channel, so a write cannot hold "time"`,
					idx,
				))),
			))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
			Expect(read(ctx)).To(BeEmpty())
			Expect(stamps(ctx, idx)).To(Equal([]telem.TimeStamp{sec(10), sec(11)}))
		},
			Entry("the index alone", false),
			Entry("the index and data", true),
		)

		It("Should store samples written ahead of the source once the source "+
			"commits their stamps", func(ctx SpecContext) {
			s := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{idx, src},
				Start: sec(5),
			}))
			DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
			stamp(s, 5, 6)
			w := MustSucceed(openTimeOf(ctx, 7))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			Expect(w.Write(frame.NewUnary(a, telem.NewSeriesV[int64](1, 2, 3)))).
				To(BeTrue())
			commit(w)
			Expect(read(ctx)).To(BeEmpty())
			stamp(s, 7, 8, 9)
			end, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(sec(9) + 1))
			stored := read(ctx)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(stored[0].TimeRange).To(Equal(sec(7).Range(sec(9) + 1)))
		})

		DescribeTable("Should fail the wait for samples written ahead of the source "+
			"once no writer of the source can write their start, with an error of "+
			"time_of that names the source", func(ctx SpecContext, commits bool) {
			s := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{idx, src},
				Start: sec(5),
			}))
			stamp(s, 5, 6)
			w := MustSucceed(openTimeOf(ctx, 7))
			Expect(w.Write(frame.NewUnary(a, telem.NewSeriesV[int64](1, 2)))).
				To(BeTrue())
			commit(w)
			Expect(s.Close()).To(Succeed())
			unsampled := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(func(err error) bool {
					return errors.Is(err, cesium.ErrNoSampleAtStart)
				}, "is cesium.ErrNoSampleAtStart"),
				WithTransform(func(err error) []string {
					return MustBeOk(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"time_of"})),
				MatchError(ContainSubstring(text(
					"time_of: channel <%d>: has no sample at the start. A writer "+
						"with time_of starts at a sample of that channel",
					src,
				))),
			)
			if commits {
				Expect(w.Commit()).Error().To(unsampled)
			}
			Expect(w.Close()).To(unsampled)
			Expect(read(ctx)).To(BeEmpty())
		},
			Entry("at the next commit", true),
			Entry("at the close", false),
		)

		DescribeTable("Should refuse a control handoff of a channel into or out of a "+
			"time_of writer with an error that names the channel and its source, and "+
			"keep the channel with its holder", func(ctx SpecContext, intoTimeOf bool) {
			writeSource(ctx, 10, 11, 12, 13)
			plain := writer.Config{
				ControlSubject: control.Subject{Key: "plain", Name: "plain"},
				Keys:           channel.Keys{idx, a},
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
					Expect(holder.Write(frameOf(
						channel.Keys{idx, a},
						telem.NewSeriesSecondsTSV(telem.TimeStamp(13+n)),
						values(1),
					))).To(BeTrue())
				} else {
					Expect(holder.Write(frame.NewUnary(a, telem.NewSeriesV[int64](n)))).
						To(BeTrue())
				}
				commit(holder)
			}
			holderWrite(1)
			takerCfg.Authorities = []control.Authority{200}
			taker := MustSucceed(open(ctx, takerCfg))
			var fr frame.Frame
			if intoTimeOf {
				fr = frame.NewUnary(a, telem.NewSeriesV[int64](7))
			} else {
				fr = frameOf(
					channel.Keys{idx, a},
					telem.NewSeriesSecondsTSV(20),
					values(1),
				)
			}
			refused := SatisfyAll(
				MatchError(errors.ErrUnsupported),
				MatchError(ContainSubstring(
					"a handoff moves no key into or out of a group with a source",
				)),
				MatchError(ContainSubstring(text("channel <%d>", a))),
				MatchError(ContainSubstring(text("source <%d>", src))),
			)
			Expect(taker.Write(fr)).Error().To(refused)
			Expect(taker.Close()).To(refused)
			holderWrite(2)
			Expect(holder.Close()).To(Succeed())
		},
			Entry("into a time_of writer", true),
			Entry("out of a time_of writer", false),
		)

		It("Should fail the next commit after a delete of the source with a not "+
			"found error that names the source", func(ctx SpecContext) {
			writeSource(ctx, 10, 11, 12)
			w := MustSucceed(openTimeOf(ctx, 10))
			Expect(w.Write(frame.NewUnary(a, telem.NewSeriesV[int64](1)))).
				To(BeTrue())
			commit(w)
			Expect(db.Delete([]cesium.ChannelKey{uint32(src)})).To(Succeed())
			Expect(w.Write(frame.NewUnary(a, telem.NewSeriesV[int64](2)))).
				To(BeTrue())
			deleted := SatisfyAll(
				MatchError(ContainSubstring("the source of the group was deleted")),
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(text("channel <%d>", src))),
			)
			Expect(w.Commit()).Error().To(deleted)
			Expect(w.Close()).To(deleted)
			stored := read(ctx)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1))
		})
	})

	Describe("Open", func() {
		var i1, i2, a, b, v channel.Key
		BeforeEach(func(ctx SpecContext) {
			i1, i2 = index(ctx), index(ctx)
			a, b = data(ctx, i1), data(ctx, i2)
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
			Entry("a group with auto_index", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a},
					AutoIndex:  new(true),
					TimeGroups: []channel.Keys{{a}},
				}
			}, "time_groups", "a writer takes one kind of time"),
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
			Entry("an index in a group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{i1, a},
					TimeGroups: []channel.Keys{{i1, a}},
				}
			}, "time_groups.0", "is an index channel. It times its group"),
			Entry("a stored channel in no group", func() writer.Config {
				return writer.Config{
					Keys:       channel.Keys{a, b},
					TimeGroups: []channel.Keys{{a}},
				}
			}, "time_groups", "is in no time group"),
			Entry("arrival_timed with no stored channel", func() writer.Config {
				return writer.Config{Keys: channel.Keys{v}, ArrivalTimed: new(true)}
			}, "arrival_timed", "no channel of the writer has stored time"),
			Entry("an index source of time_of", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a},
					TimeOf: i2,
					Start:  10 * telem.SecondTS,
				}
			}, "time_of", "times itself, so it cannot be the time_of source. Name a "+
				"channel that it times"),
			Entry("a virtual source of time_of", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a},
					TimeOf: v,
					Start:  10 * telem.SecondTS,
				}
			}, "time_of", "is the time_of source, and has no stored time"),
			Entry("an index that takes the time of another channel",
				func() writer.Config {
					return writer.Config{
						Keys:   channel.Keys{i1},
						TimeOf: b,
						Start:  10 * telem.SecondTS,
					}
				}, "time_of", "is an index channel, so it cannot take the time of "+
					"another channel"),
			Entry("a channel with another index than the time_of source",
				func() writer.Config {
					return writer.Config{
						Keys:   channel.Keys{a},
						TimeOf: b,
						Start:  10 * telem.SecondTS,
					}
				}, "time_of", "Both need the same index channel"),
			Entry("a time_of writer that only streams", func() writer.Config {
				return writer.Config{
					Keys:   channel.Keys{a},
					TimeOf: b,
					Start:  10 * telem.SecondTS,
					Mode:   writer.ModeStreamOnly,
				}
			}, "time_of", "cannot only stream"),
		)

		It("Should fail an open of a group whose index outside keys has samples at "+
			"or after the start", func(ctx SpecContext) {
			w := mustOpen(ctx, writer.Config{
				Keys:  channel.Keys{i2, b},
				Start: 10 * telem.SecondTS,
			})
			Expect(w.Write(frameOf(
				channel.Keys{i2, b},
				telem.NewSeriesSecondsTSV(10),
				values(1),
			))).To(BeTrue())
			commit(w)
			d := data(ctx, i1)
			Expect(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "late", Name: "late"},
				Keys:           channel.Keys{i1, a, d, b},
				Start:          5 * telem.SecondTS,
				TimeGroups:     []channel.Keys{{a}, {d, b}},
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text(
					"time_groups.1: channel <%d>: already has samples at or after "+
						"the start",
					b,
				))),
			))
		})

		DescribeTable("Should fail an open that declares time on the old storage "+
			"layout", func(
			ctx SpecContext,
			declare func(idx, d channel.Key) writer.Config,
			field string,
		) {
			old := openTestDB(ctx, fs.NewMem(), false)
			idx, d := old.createIndexed(ctx, telem.Int64T)
			cfg := declare(channel.Key(idx), channel.Key(d))
			cfg.ControlSubject = testSubject
			Expect(old.svc.Open(context.WithoutCancel(ctx), cfg)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					field+": the Core's storage layout does not take declared time",
				)),
			))
		},
			Entry("time groups", func(idx, d channel.Key) writer.Config {
				return writer.Config{
					Keys:       channel.Keys{idx, d},
					TimeGroups: []channel.Keys{{d}},
				}
			}, "time_groups"),
			Entry("arrival_timed", func(_, d channel.Key) writer.Config {
				return writer.Config{Keys: channel.Keys{d}, ArrivalTimed: new(true)}
			}, "arrival_timed"),
			Entry("time_of", func(idx, d channel.Key) writer.Config {
				return writer.Config{
					Keys:   channel.Keys{d},
					TimeOf: idx,
					Start:  10 * telem.SecondTS,
				}
			}, "time_of"),
		)

		It("Should return one clock per group, in the order of the groups", func() {
			cfg := writer.Config{TimeGroups: []channel.Keys{{b}, {a}}}
			indexOf := map[channel.Key]channel.Key{a: i1, b: i2}
			Expect(cfg.GroupClocks(func(k channel.Key) channel.Key {
				return indexOf[k]
			})).To(Equal(channel.Keys{i2, i1}))
		})

		It("Should return the clock of a set for each of its groups", func() {
			c, d := channel.Key(GenerateChannelKey()), channel.Key(GenerateChannelKey())
			cfg := writer.Config{TimeGroups: []channel.Keys{{b}, {a, c}, {d}}}
			indexOf := map[channel.Key]channel.Key{a: i1, b: i2, c: i2, d: i1}
			Expect(cfg.GroupClocks(func(k channel.Key) channel.Key {
				return indexOf[k]
			})).To(Equal(channel.Keys{i2, i2, i2}))
		})
	})
})
