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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Time groups", func() {
	var db *testDB
	BeforeEach(func(ctx SpecContext) { db = mustOpenLogDBOnFS(ctx, fs.NewMem()) })

	index := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		return channel.Key(key)
	}
	data := func(ctx SpecContext, idx channel.Key) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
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

	Describe("Open", func() {
		var i1, i2, a, b, v channel.Key
		BeforeEach(func(ctx SpecContext) {
			i1, i2 = index(ctx), index(ctx)
			a, b = data(ctx, i1), data(ctx, i2)
			v = channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesium.Channel{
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

		It("Should fail a time_of open that passes each check, since writers "+
			"cannot take it yet", func(ctx SpecContext) {
			c := data(ctx, i1)
			Expect(open(ctx, writer.Config{
				Keys:   channel.Keys{a},
				TimeOf: c,
				Start:  10 * telem.SecondTS,
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("time_of: the Core cannot write channels "+
					"that take the time of another channel yet")),
			))
		})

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
			old := mustOpenDBOnFS(ctx, fs.NewMem())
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
