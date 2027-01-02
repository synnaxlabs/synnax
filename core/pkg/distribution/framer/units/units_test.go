// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	pt1 channel.Key = 1
	pt2 channel.Key = 2
)

var errResolve = errors.New("the store is closed")

// records resolves channels, and counts how often it resolved each one.
type records struct {
	channels map[channel.Key]channel.Channel
	resolved map[channel.Key]int
	err      error
}

func newRecords(channels ...channel.Channel) *records {
	r := &records{
		channels: make(map[channel.Key]channel.Channel),
		resolved: make(map[channel.Key]int),
	}
	for _, ch := range channels {
		r.channels[ch.RawKey] = ch
	}
	return r
}

func (r *records) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	if r.err != nil {
		return nil, r.err
	}
	found := make(map[channel.Key]channel.Channel)
	for _, key := range keys {
		r.resolved[key]++
		if ch, ok := r.channels[key]; ok {
			found[key] = ch
		}
	}
	return found, nil
}

// channelWith returns pt1 with the units of texts, whose new samples have unit.
func channelWith(unit uint16, texts map[uint16]string) channel.Channel {
	return channel.Channel{RawKey: pt1, Name: "pt_1", Unit: unit, Units: texts}
}

// seriesIn returns a float64 series of values in the unit with key.
func seriesIn(key uint16, values ...float64) telem.Series {
	s := telem.NewSeries(values)
	s.Unit = key
	return s
}

var _ = Describe("Units", func() {
	open := func(
		ctx context.Context,
		r *records,
		s units.Selection,
		keys ...channel.Key,
	) *units.Reader {
		GinkgoHelper()
		reader := units.NewReader(r)
		Expect(reader.Update(ctx, s, keys)).To(Succeed())
		return reader
	}

	Describe("Selection", func() {
		DescribeTable("IsZero",
			func(s units.Selection, expected bool) {
				Expect(s.IsZero()).To(Equal(expected))
			},
			Entry("no unit", units.Selection{Texts: map[channel.Key]string{}}, true),
			Entry("the stored units", units.Selection{Stored: true}, false),
			Entry("a unit by text",
				units.Selection{Texts: map[channel.Key]string{pt1: "psi"}}, false),
			Entry("a unit by key",
				units.Selection{Keys: map[channel.Key]uint16{pt1: 0}}, false),
		)

		Describe("Validate", func() {
			It("Should accept a unit for each of two channels", func() {
				Expect(units.Selection{
					Texts: map[channel.Key]string{pt1: "psi"},
					Keys:  map[channel.Key]uint16{pt2: 3},
				}.Validate()).To(Succeed())
			})
			DescribeTable("Should refuse a selection that names no one unit",
				func(s units.Selection, message string) {
					Expect(s.Validate()).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
				},
				Entry(
					"a blank text",
					units.Selection{Texts: map[channel.Key]string{pt1: " "}},
					"units.texts.1",
				),
				Entry(
					"a text and a key for one channel",
					units.Selection{
						Texts: map[channel.Key]string{pt1: "psi"},
						Keys:  map[channel.Key]uint16{pt1: 0},
					},
					"a channel cannot have a unit by text and by key",
				),
			)
		})
	})

	Describe("Mixed", func() {
		pressure := func(unit uint16) channel.Channel {
			ch := channelWith(unit, map[uint16]string{1: "psi", 2: "bar", 3: "V"})
			ch.DataType = telem.Float32T
			return ch
		}
		text := func(s string) units.Selection {
			return units.Selection{Texts: map[channel.Key]string{pt1: s}}
		}

		DescribeTable("Should return the two units of samples that do not mix",
			func(
				ch channel.Channel,
				s units.Selection,
				keys []uint16,
				mixed ...string,
			) {
				Expect(MustSucceed(s.Mixed(ch, keys))).To(HaveExactElements(mixed))
			},
			Entry("in a unit that does not convert",
				pressure(1), units.Selection{}, []uint16{1, 2, 3}, "psi", "V",
			),
			Entry("in one unit, for a reader in another kind",
				pressure(1), text("degC"), []uint16{1}, "°C", "psi",
			),
			Entry(
				"as they were recorded",
				pressure(
					1,
				),
				units.Selection{Stored: true},
				[]uint16{2, 1},
				"bar",
				"psi",
			),
			Entry("for a channel that no longer has a unit",
				pressure(4), units.Selection{}, []uint16{0, 1, 2}, "psi", "bar",
			),
		)

		DescribeTable(
			"Should return none for samples that do",
			func(ch channel.Channel, s units.Selection, keys ...uint16) {
				Expect(MustSucceed(s.Mixed(ch, keys))).To(BeEmpty())
			},
			Entry(
				"which convert",
				pressure(1),
				units.Selection{},
				uint16(1),
				uint16(2),
			),
			Entry("which have no unit",
				pressure(1), units.Selection{}, uint16(0), uint16(1), telem.UnknownUnit,
			),
			Entry("as they were recorded in one unit",
				pressure(1), units.Selection{Stored: true}, uint16(0), uint16(2),
			),
			Entry("of a channel with no samples", pressure(1), text("V")),
			Entry("of a channel with no numbers",
				channel.Channel{
					RawKey:   pt1,
					DataType: telem.StringT,
					Unit:     1,
					Units:    map[uint16]string{1: "psi", 3: "V"},
				},
				units.Selection{}, uint16(1), uint16(3),
			),
		)

		DescribeTable("Should refuse",
			func(s units.Selection, path string) {
				Expect(s.Mixed(pressure(1), []uint16{1})).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
			},
			Entry("a unit with no text", text(" "), "units.texts.1"),
			Entry("a unit that the channel never had",
				units.Selection{Keys: map[channel.Key]uint16{pt1: 9}}, "units.keys.1",
			),
		)
	})

	Describe("Reader", func() {
		DescribeTable("Should give a series in the unit of the reader",
			func(
				ctx SpecContext,
				ch channel.Channel,
				s units.Selection,
				in telem.Series,
				out telem.Series,
			) {
				reader := open(ctx, newRecords(ch), s, pt1)
				fr := frame.NewUnary(pt1, in)
				got := MustSucceed(reader.Convert(ctx, fr))
				Expect(got.Get(pt1).Series).To(Equal([]telem.Series{out}))
				Expect(fr.Get(pt1).Series).To(Equal([]telem.Series{in}))
			},
			Entry("that is the one of the series",
				channelWith(1, map[uint16]string{0: "bar", 1: "psi"}),
				units.Selection{},
				seriesIn(1, 50),
				seriesIn(1, 50),
			),
			Entry("from an older unit of the channel",
				channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"}),
				units.Selection{},
				seriesIn(0, 2500),
				seriesIn(1, 2.5),
			),
			Entry("from the unit of a channel created with one",
				channelWith(0, map[uint16]string{0: "kPa"}),
				units.Selection{Texts: map[channel.Key]string{pt1: "MPa"}},
				seriesIn(0, 2500),
				seriesIn(telem.NamedUnit, 2.5),
			),
			Entry("that the reader names by the text of an older one",
				channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"}),
				units.Selection{Texts: map[channel.Key]string{pt1: " KPA "}},
				seriesIn(1, 2.5),
				seriesIn(0, 2500),
			),
			Entry("that the reader names by key",
				channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"}),
				units.Selection{Keys: map[channel.Key]uint16{pt1: 0}},
				seriesIn(1, 2.5),
				seriesIn(0, 2500),
			),
			Entry("from another key with the same text",
				channelWith(2, map[uint16]string{0: "psi", 1: "bar", 2: "psi"}),
				units.Selection{},
				seriesIn(0, 50),
				seriesIn(2, 50),
			),
			Entry("from another key with the same unknown text",
				channelWith(2, map[uint16]string{0: "clicks", 1: "bar", 2: "clicks"}),
				units.Selection{},
				seriesIn(0, 50),
				seriesIn(2, 50),
			),
			Entry("from a lost unit that can only have been one",
				channelWith(0, map[uint16]string{0: "kPa"}),
				units.Selection{Texts: map[channel.Key]string{pt1: "MPa"}},
				seriesIn(telem.UnknownUnit, 2500),
				seriesIn(telem.NamedUnit, 2.5),
			),
		)

		DescribeTable("Should leave a series that does not convert as it is",
			func(
				ctx SpecContext,
				ch channel.Channel,
				s units.Selection,
				in telem.Series,
			) {
				reader := open(ctx, newRecords(ch), s, pt1)
				got := MustSucceed(reader.Convert(ctx, frame.NewUnary(pt1, in)))
				Expect(got.Get(pt1).Series).To(Equal([]telem.Series{in}))
			},
			Entry("in volts for a reader in psi",
				channelWith(1, map[uint16]string{0: "V", 1: "psi"}),
				units.Selection{},
				seriesIn(0, 2.5),
			),
			Entry("in a unit that Synnax does not know",
				channelWith(1, map[uint16]string{0: "clicks", 1: "psi"}),
				units.Selection{},
				seriesIn(0, 2.5),
			),
			Entry("for a reader in a unit that Synnax does not know",
				channelWith(1, map[uint16]string{0: "psi", 1: "clicks"}),
				units.Selection{},
				seriesIn(0, 2.5),
			),
			Entry("with no unit",
				channelWith(1, map[uint16]string{1: "psi"}),
				units.Selection{},
				seriesIn(0, 2.5),
			),
			Entry("for a reader with no unit",
				channelWith(2, map[uint16]string{0: "V", 1: "psi", 2: ""}),
				units.Selection{},
				seriesIn(1, 2.5),
			),
			Entry("whose lost unit can have been one of two",
				channelWith(1, map[uint16]string{0: "bar", 1: "psi"}),
				units.Selection{},
				seriesIn(telem.UnknownUnit, 2.5),
			),
			Entry("whose lost unit can have been none",
				channelWith(1, map[uint16]string{1: "psi"}),
				units.Selection{},
				seriesIn(telem.UnknownUnit, 2.5),
			),
			Entry("for a reader of the stored samples",
				channelWith(1, map[uint16]string{0: "bar", 1: "psi"}),
				units.Selection{Stored: true},
				seriesIn(0, 2.5),
			),
		)

		It("Should say that a series has no unit after its channel lost it", func(
			ctx SpecContext,
		) {
			ch := channelWith(1, map[uint16]string{0: "bar", 1: "psi"})
			r := newRecords(ch)
			reader := open(ctx, r, units.Selection{}, pt1)
			ch.Unit, ch.Units = 2, map[uint16]string{0: "bar", 1: "psi", 2: ""}
			r.channels[pt1] = ch
			Expect(reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(2, 2.5)))).
				To(Equal(frame.NewUnary(pt1, seriesIn(telem.UnknownUnit, 2.5))))
		})

		It("Should leave a series of a channel that it does not have", func(
			ctx SpecContext,
		) {
			r := newRecords(channelWith(1, map[uint16]string{0: "bar", 1: "psi"}))
			reader := open(ctx, r, units.Selection{}, pt2)
			in := frame.NewUnary(pt1, seriesIn(0, 2.5))
			Expect(MustSucceed(reader.Convert(ctx, in))).To(Equal(in))
			Expect(r.resolved[pt1]).To(BeZero())
		})

		It("Should give a series with no numbers the unit of the reader", func(
			ctx SpecContext,
		) {
			reader := open(
				ctx,
				newRecords(channelWith(1, map[uint16]string{0: "V", 1: "psi"})),
				units.Selection{},
				pt1,
			)
			s := telem.NewSeriesV("open")
			got := MustSucceed(reader.Convert(ctx, frame.NewUnary(pt1, s)))
			s.Unit = 1
			Expect(got.Get(pt1).Series).To(Equal([]telem.Series{s}))
		})

		It("Should convert only the kept series of a filtered frame", func(
			ctx SpecContext,
		) {
			reader := open(
				ctx,
				newRecords(channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"})),
				units.Selection{},
				pt1,
			)
			fr := frame.NewMulti(
				channel.Keys{pt2, pt1, pt1},
				[]telem.Series{seriesIn(3, 1), seriesIn(0, 1000), seriesIn(1, 7)},
			).KeepKeys(set.New(pt1))
			got := MustSucceed(reader.Convert(ctx, fr))
			Expect(got.KeysSlice()).To(Equal([]channel.Key{pt1, pt1}))
			Expect(got.SeriesSlice()).To(Equal(
				[]telem.Series{seriesIn(1, 1), seriesIn(1, 7)},
			))
			Expect(fr.SeriesSlice()).To(Equal(
				[]telem.Series{seriesIn(0, 1000), seriesIn(1, 7)},
			))
		})

		Describe("ConvertStrict", func() {
			mixed := channelWith(1, map[uint16]string{0: "V", 1: "psi", 2: "psia"})

			It("Should leave out only the series that do not convert", func(
				ctx SpecContext,
			) {
				reader := open(ctx, newRecords(mixed), units.Selection{}, pt1, pt2)
				in := frame.NewMulti(
					channel.Keys{pt1, pt2, pt1, pt1, pt1},
					[]telem.Series{
						seriesIn(0, 2.5),
						seriesIn(0, 7),
						seriesIn(1, 30),
						seriesIn(0, 2.6),
						seriesIn(2, 14.7),
					},
				)
				kept, errs := MustSucceed2(reader.ConvertStrict(ctx, in))
				Expect(kept).To(Equal(frame.NewMulti(
					channel.Keys{pt2, pt1},
					[]telem.Series{seriesIn(0, 7), seriesIn(1, 30)},
				)))
				Expect(errs).To(Equal([]units.MixedError{
					{Key: pt1, Name: "pt_1", From: "V", To: "psi"},
					{Key: pt1, Name: "pt_1", From: "psia", To: "psi"},
				}))
				Expect(in.Count()).To(Equal(5))
			})

			It("Should name a channel that got its first unit after the open", func(
				ctx SpecContext,
			) {
				r := newRecords(channelWith(0, nil))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(2, map[uint16]string{1: "psi", 2: "V"})
				_, errs := MustSucceed2(reader.ConvertStrict(
					ctx, frame.NewUnary(pt1, seriesIn(2, 2.5)),
				))
				Expect(errs).To(HaveExactElements(MatchError(
					"channel pt_1 (1) has samples in V, which do not convert to psi",
				)))
			})

			It("Should convert the series that do", func(ctx SpecContext) {
				r := newRecords(channelWith(1, map[uint16]string{0: "kPa", 1: "Pa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				kept, errs := MustSucceed2(reader.ConvertStrict(
					ctx, frame.NewUnary(pt1, seriesIn(0, 2.5)),
				))
				Expect(kept).To(Equal(frame.NewUnary(pt1, seriesIn(1, 2500))))
				Expect(errs).To(BeEmpty())
			})

			DescribeTable("Should keep a series",
				func(
					ctx SpecContext,
					ch channel.Channel,
					s units.Selection,
					in telem.Series,
				) {
					reader := open(ctx, newRecords(ch), s, pt1)
					kept, errs := MustSucceed2(reader.ConvertStrict(
						ctx, frame.NewUnary(pt1, in),
					))
					Expect(kept).To(Equal(frame.NewUnary(pt1, in)))
					Expect(errs).To(BeEmpty())
				},
				Entry("with no unit",
					channelWith(1, map[uint16]string{1: "psi"}),
					units.Selection{},
					seriesIn(0, 2.5),
				),
				Entry("for a reader with no unit",
					channelWith(2, map[uint16]string{1: "psi", 2: ""}),
					units.Selection{},
					seriesIn(1, 2.5),
				),
				Entry("whose lost unit can be one of two",
					channelWith(1, map[uint16]string{0: "V", 1: "psi"}),
					units.Selection{},
					seriesIn(telem.UnknownUnit, 2.5),
				),
				Entry("for a reader of the stored samples",
					channelWith(1, map[uint16]string{0: "V", 1: "psi"}),
					units.Selection{Stored: true},
					seriesIn(0, 2.5),
				),
			)

			It("Should return the error of the resolver", func(ctx SpecContext) {
				r := newRecords(channelWith(1, map[uint16]string{0: "V", 1: "psi"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.err = errResolve
				fr, errs, err := reader.ConvertStrict(
					ctx, frame.NewUnary(pt1, seriesIn(5, 2.5)),
				)
				Expect(err).To(MatchError(errResolve))
				Expect(fr).To(BeZero())
				Expect(errs).To(BeEmpty())
			})

			It("Should name the channel and both units", func() {
				Expect(units.MixedError{
					Key: pt1, Name: "pt_1", From: "V", To: "psi",
				}).To(MatchError(
					"channel pt_1 (1) has samples in V, which do not convert to psi",
				))
			})
		})

		Describe("A unit that the channel gets later", func() {
			It("Should convert it to the unit of the reader", func(ctx SpecContext) {
				r := newRecords(channelWith(0, map[uint16]string{0: "kPa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"})
				for range 3 {
					got := MustSucceed(
						reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(1, 2.5))),
					)
					Expect(got.Get(pt1).Series).To(Equal(
						[]telem.Series{seriesIn(0, 2500)},
					))
				}
				Expect(r.resolved[pt1]).To(Equal(2))
			})

			It("Should leave the first unit of the channel as it is", func(
				ctx SpecContext,
			) {
				r := newRecords(channelWith(0, nil))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, map[uint16]string{1: "psi"})
				fr := frame.NewUnary(pt1, seriesIn(1, 50))
				got := MustSucceed(reader.Convert(ctx, fr))
				Expect(got.Get(pt1).Series).To(Equal(fr.Get(pt1).Series))
			})

			DescribeTable("Should convert to the first unit of a channel that had none",
				func(ctx SpecContext, after map[uint16]string, first uint16) {
					r := newRecords(channelWith(0, nil))
					reader := open(ctx, r, units.Selection{}, pt1)
					r.channels[pt1] = channelWith(2, after)
					again := open(ctx, r, reader.Selection(), pt1)
					for _, reader := range []*units.Reader{reader, again} {
						got := MustSucceed(
							reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(2, 2.5))),
						)
						Expect(got.Get(pt1).Series).To(Equal(
							[]telem.Series{seriesIn(first, 2500)},
						))
						Expect(reader.Selection().Keys).
							To(Equal(map[channel.Key]uint16{pt1: first}))
					}
				},
				Entry("when samples from before the unit keep none",
					map[uint16]string{0: "", 1: "kPa", 2: "MPa"}, uint16(1)),
				Entry("when a person labels those samples",
					map[uint16]string{0: "kPa", 2: "MPa"}, uint16(0)),
			)

			It("Should return the error of the resolver", func(ctx SpecContext) {
				r := newRecords(channelWith(0, map[uint16]string{0: "kPa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.err = errResolve
				Expect(reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(1, 2.5)))).
					Error().To(MatchError(errResolve))
			})
		})

		DescribeTable("Should keep its numbers when a person labels a unit again",
			func(ctx SpecContext, before, after map[uint16]string, key uint16) {
				r := newRecords(channelWith(1, before))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, after)
				// A series in a unit that the reader does not know gets the record
				// again.
				MustSucceed(reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(7, 1))))
				got := MustSucceed(
					reader.Convert(ctx, frame.NewUnary(pt1, seriesIn(key, 2500))),
				)
				old := open(
					ctx,
					newRecords(channelWith(1, before)),
					units.Selection{},
					pt1,
				)
				Expect(got).To(Equal(MustSucceed(
					old.Convert(ctx, frame.NewUnary(pt1, seriesIn(key, 2500))),
				)))
			},
			Entry("that had another label",
				map[uint16]string{0: "kPa", 1: "MPa"},
				map[uint16]string{0: "bar", 1: "MPa", 7: "psi"},
				uint16(0),
			),
			Entry("that is the unit of the reader",
				map[uint16]string{0: "kPa", 1: "MPa"},
				map[uint16]string{0: "kPa", 1: "psi", 7: "psi"},
				uint16(0),
			),
			Entry("that had no label",
				map[uint16]string{1: "MPa"},
				map[uint16]string{0: "kPa", 1: "MPa", 7: "psi"},
				uint16(0),
			),
		)

		Describe("Update", func() {
			It("Should keep the unit of a channel that stays", func(ctx SpecContext) {
				r := newRecords(channelWith(0, map[uint16]string{0: "kPa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"})
				r.channels[pt2] = channel.Channel{
					RawKey: pt2, Unit: 1, Units: map[uint16]string{1: "V"},
				}
				Expect(reader.Update(ctx, units.Selection{}, channel.Keys{pt1, pt2})).
					To(Succeed())
				Expect(
					reader.Selection().Keys,
				).To(Equal(map[channel.Key]uint16{pt1: 0, pt2: 1}))
				Expect(r.resolved).To(Equal(map[channel.Key]int{pt1: 1, pt2: 1}))
			})

			It("Should change the unit of a channel that the selection names", func(
				ctx SpecContext,
			) {
				r := newRecords(channelWith(0, map[uint16]string{0: "kPa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"})
				Expect(reader.Update(
					ctx,
					units.Selection{Keys: map[channel.Key]uint16{pt1: 1}},
					channel.Keys{pt1},
				)).To(Succeed())
				Expect(
					reader.Selection().Keys,
				).To(Equal(map[channel.Key]uint16{pt1: 1}))
			})

			It("Should give a channel that comes back its unit of that time", func(
				ctx SpecContext,
			) {
				r := newRecords(channelWith(0, map[uint16]string{0: "kPa"}))
				reader := open(ctx, r, units.Selection{}, pt1)
				r.channels[pt1] = channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"})
				Expect(reader.Update(ctx, units.Selection{}, nil)).To(Succeed())
				Expect(reader.Update(ctx, units.Selection{}, channel.Keys{pt1})).
					To(Succeed())
				Expect(
					reader.Selection().Keys,
				).To(Equal(map[channel.Key]uint16{pt1: 1}))
			})

			It("Should go from the stored units to the ones of the channels", func(
				ctx SpecContext,
			) {
				r := newRecords(channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"}))
				reader := open(ctx, r, units.Selection{Stored: true}, pt1)
				Expect(reader.Selection().Keys).To(BeEmpty())
				Expect(r.resolved).To(BeEmpty())
				Expect(reader.Update(ctx, units.Selection{}, channel.Keys{pt1})).
					To(Succeed())
				Expect(
					reader.Selection().Keys,
				).To(Equal(map[channel.Key]uint16{pt1: 1}))
			})

			It("Should return the error of the resolver", func(ctx SpecContext) {
				r := newRecords()
				r.err = errResolve
				Expect(units.NewReader(r).
					Update(ctx, units.Selection{}, channel.Keys{pt1})).
					To(MatchError(errResolve))
			})
		})

		Describe("Set", func() {
			DescribeTable("Should refuse a unit that the channel cannot give",
				func(s units.Selection, message string) {
					ch := channelWith(1, map[uint16]string{1: "psi"})
					Expect(units.NewReader(newRecords()).
						Set(s, map[channel.Key]channel.Channel{pt1: ch})).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(message)),
						))
				},
				Entry("a key that it never had",
					units.Selection{Keys: map[channel.Key]uint16{pt1: 2}},
					`channel "pt_1" has no unit 2`,
				),
				Entry(
					"the key of a lost unit",
					units.Selection{
						Keys: map[channel.Key]uint16{pt1: telem.UnknownUnit},
					},
					`channel "pt_1" has no unit 65535`,
				),
				Entry("a blank text",
					units.Selection{Texts: map[channel.Key]string{pt1: ""}},
					"units.texts.1",
				),
			)
		})

		Describe("Selection", func() {
			It("Should give another reader the same units later", func(
				ctx SpecContext,
			) {
				r := newRecords(
					channelWith(1, map[uint16]string{0: "kPa", 1: "MPa"}),
					channel.Channel{RawKey: pt2, Units: map[uint16]string{0: "V"}},
					channel.Channel{RawKey: 3},
				)
				first := open(ctx, r, units.Selection{
					Texts: map[channel.Key]string{pt2: "mV"},
				}, pt1, pt2, 3)
				Expect(first.Selection()).To(Equal(units.Selection{
					Texts: map[channel.Key]string{pt2: "mV"},
					Keys:  map[channel.Key]uint16{pt1: 1, 3: 0},
				}))
				r.channels[pt1] = channelWith(
					2, map[uint16]string{0: "kPa", 1: "MPa", 2: "bar"},
				)
				r.channels[3] = channel.Channel{
					RawKey: 3, Unit: 1, Units: map[uint16]string{1: "psi"},
				}
				second := open(ctx, r, first.Selection(), pt1, pt2, 3)
				By("Naming the first unit of the channel that had none")
				want := first.Selection()
				want.Keys[3] = 1
				Expect(second.Selection()).To(Equal(want))
			})

			It("Should keep the stored units", func(ctx SpecContext) {
				reader := open(ctx, newRecords(), units.Selection{Stored: true}, pt1)
				Expect(reader.Selection().Stored).To(BeTrue())
			})
		})
	})
})
