// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// barInPSI is one bar in psi.
const barInPSI = 14.503773773020923

var _ = Describe("Units", func() {
	type units = map[channel.UnitKey]string
	const (
		// firstPSI is the key of psi as the first unit of a channel.
		firstPSI channel.UnitKey = 7483
		// laterBar and laterV are the keys of units after the first one.
		laterBar, laterV channel.UnitKey = 55294, 55973
	)
	var (
		n   testutil.Node
		cfg framer.ServiceConfig
		svc *framer.Service
		ch  channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		cfg = newFramerConfig(ctx, n)
		svc = MustSucceed(framer.OpenService(ctx, cfg))
		DeferClose(svc)
		StartRun(svc.Run)
		ch = channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Float64T,
			Units:    units{channel.UnlabeledUnit: "psi"},
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
	})
	// write writes a sample to ch at second, in unit, or in the unit of ch when unit is
	// empty.
	writeWith := func(
		ctx context.Context,
		second telem.TimeStamp,
		value float64,
		cfg framer.WriterConfig,
	) {
		GinkgoHelper()
		cfg.ControlSubject = testSubject
		cfg.Keys = channel.Keys{ch.Key()}
		cfg.Start = second * telem.SecondTS
		w := MustSucceed(svc.OpenWriter(ctx, cfg))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeriesSecondsTSV(second), telem.NewSeriesV(value)},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	write := func(
		ctx context.Context,
		second telem.TimeStamp,
		value float64,
		unit string,
	) {
		GinkgoHelper()
		writeWith(ctx, second, value, framer.WriterConfig{
			Units: map[channel.Key]string{ch.Key(): unit},
		})
	}
	retrieve := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		var stored channel.Channel
		Expect(cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&stored).
			Exec(ctx, n.DB)).To(Succeed())
		return stored
	}
	applyTo := func(ctx context.Context, key channel.Key, acts ...channel.Action) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := cfg.Channel.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})).To(Succeed())
	}
	apply := func(ctx context.Context, acts ...channel.Action) {
		GinkgoHelper()
		applyTo(ctx, ch.Key(), acts...)
	}
	label := func(key channel.UnitKey, text string) channel.Action {
		return channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: key, Unit: text},
		)
	}
	// read returns the stored series of key as an iterator with selection gives them,
	// and the error of the iterator.
	read := func(
		ctx context.Context,
		key channel.Key,
		selection framer.UnitSelection,
	) ([]telem.Series, error) {
		GinkgoHelper()
		iter := MustSucceed(svc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{key},
			Units:  selection,
			Bounds: telem.TimeRangeMax,
		}))
		var series []telem.Series
		for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
			series = append(series, iter.Value().Get(key).Series...)
		}
		return series, iter.Close()
	}
	values := func(series []telem.Series) []float64 {
		GinkgoHelper()
		all := make([]float64, 0, len(series))
		for _, s := range series {
			all = append(all, s.Unmarshal[float64]()...)
		}
		return all
	}
	about := func(expected float64) OmegaMatcher {
		return BeNumerically("~", expected, 1e-9)
	}
	in := func(text string) framer.UnitSelection {
		return framer.UnitSelection{Texts: map[channel.Key]string{ch.Key(): text}}
	}
	// stream streams key in the units of selection, and returns the frames after the
	// open acknowledgment.
	stream := func(
		ctx context.Context,
		key channel.Key,
		selection framer.UnitSelection,
	) func() telem.Series {
		GinkgoHelper()
		s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{key},
			Units:       selection,
			SendOpenAck: true,
		}))
		sCtx, cancel := signal.Isolated()
		inlet, outlet := confluencetestutil.Attach(s, 10)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			inlet.Close()
			confluence.Drain(outlet)
			cancel()
		})
		var res framer.StreamerResponse
		Eventually(outlet.Outlet()).Should(Receive(&res))
		return func() telem.Series {
			GinkgoHelper()
			for {
				Eventually(outlet.Outlet()).Should(Receive(&res))
				if series := res.Frame.Get(key).Series; len(series) > 0 {
					return series[0]
				}
			}
		}
	}
	calculateWith := func(
		ctx context.Context,
		calc calctestutil.Calculation,
	) channel.Key {
		GinkgoHelper()
		creator := calctestutil.Creator{
			DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
		}
		calc.Handle = UniqueChannelName()
		return MustSucceed(creator.Create(ctx, calc)).Key()
	}
	calculate := func(
		ctx context.Context,
		expression string,
		uses ...channel.UnitUse,
	) channel.Key {
		GinkgoHelper()
		return calculateWith(ctx, calctestutil.Calculation{
			Expression: expression,
			Units:      uses,
		})
	}
	// change stores the calculation of output after edit.
	change := func(
		ctx context.Context,
		output channel.Key,
		edit func(calc *calculation.Calculation),
	) {
		GinkgoHelper()
		var calc calculation.Calculation
		Expect(cfg.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(output)).
			Entry(&calc).
			Exec(ctx, n.DB)).To(Succeed())
		edit(&calc)
		Expect(gorp.WrapWriter[calculation.Key, *calculation.Calculation](n.DB).
			Set(ctx, &calc)).To(Succeed())
	}

	Describe("Writer", func() {
		It("Should add a unit that the channel never had, once, and leave the unit of "+
			"the channel", func(ctx SpecContext) {
			rec := &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(cfg.Channel.Actions().OnChange(rec.Record))
			write(ctx, 1, 1, " BAR ")
			write(ctx, 2, 1, "bar")
			stored := retrieve(ctx)
			Expect(stored.UnitText()).To(Equal("psi"))
			Expect(stored.Units).To(Equal(units{0: "psi", laterBar: "bar"}))
			batches := rec.Snapshot()
			Expect(batches).To(HaveLen(1))
			Expect(
				batches[0].Actions,
			).To(Equal([]channel.Action{label(laterBar, "bar")}))
		})

		It("Should write the unit whose key it names, after a label fix too", func(
			ctx SpecContext,
		) {
			first := framer.WriterConfig{
				UnitKeys: map[channel.Key]uint16{
					ch.Key(): uint16(channel.UnlabeledUnit),
				},
			}
			writeWith(ctx, 1, 1, first)
			apply(ctx, label(channel.UnlabeledUnit, "bar"))
			writeWith(ctx, 2, 2, first)
			Expect(retrieve(ctx).Units).To(Equal(units{0: "bar"}))
			Expect(values(MustSucceed(read(ctx, ch.Key(), in("bar"))))).
				To(HaveExactElements(1.0, 2.0))
		})

		It("Should add no unit for a channel that it does not open", func(
			ctx SpecContext,
		) {
			Expect(svc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Units:          map[channel.Key]string{ch.Key() + 1: "bar"},
				Start:          telem.SecondTS,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the writer does not open it")),
			))
			Expect(retrieve(ctx).Units).To(Equal(units{0: "psi"}))
		})

		It("Should refuse a unit that is not one short line", func(ctx SpecContext) {
			Expect(svc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Units:          map[channel.Key]string{ch.Key(): "bar\npsi"},
				Start:          telem.SecondTS,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"units."+ch.Key().String()+".unit: must be one line of text",
				)),
			))
			Expect(retrieve(ctx).Units).To(Equal(units{0: "psi"}))
		})
	})

	Describe("Iterator", func() {
		BeforeEach(func(ctx SpecContext) {
			write(ctx, 1, 10, "")
			write(ctx, 2, 1, "bar")
		})

		It(
			"Should give every sample in the unit of the channel",
			func(ctx SpecContext) {
				series := MustSucceed(read(ctx, ch.Key(), framer.UnitSelection{}))
				Expect(values(series)).To(HaveExactElements(about(10), about(barInPSI)))
				Expect(series).To(HaveEach(HaveField("Unit", uint16(0))))
			},
		)

		It("Should give every sample in the unit that the reader names", func(
			ctx SpecContext,
		) {
			Expect(values(MustSucceed(read(ctx, ch.Key(), in("kPa"))))).
				To(HaveExactElements(about(1000/barInPSI), about(100)))
		})

		It("Should give the stored numbers with their units", func(ctx SpecContext) {
			series := MustSucceed(
				read(ctx, ch.Key(), framer.UnitSelection{Stored: true}),
			)
			Expect(values(series)).To(Equal([]float64{10, 1}))
			Expect(series[len(series)-1].Unit).To(Equal(uint16(laterBar)))
		})

		It("Should give samples that do not convert as they are, with their unit",
			func(ctx SpecContext) {
				write(ctx, 3, 5, "V")
				series := MustSucceed(read(ctx, ch.Key(), framer.UnitSelection{}))
				Expect(values(series)).
					To(HaveExactElements(about(10), about(barInPSI), about(5)))
				Expect(series[len(series)-1].Unit).To(Equal(uint16(laterV)))
			},
		)

		It(
			"Should refuse a unit that the channel does not have",
			func(ctx SpecContext) {
				Expect(svc.OpenIterator(ctx, framer.IteratorConfig{
					Keys: channel.Keys{ch.Key()},
					Units: framer.UnitSelection{
						Keys: map[channel.Key]uint16{ch.Key(): 7},
					},
					Bounds: telem.TimeRangeMax,
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("has no unit 7")),
				))
			},
		)

		It("Should calculate from every sample in the unit of its channel", func(
			ctx SpecContext,
		) {
			out := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
			Expect(values(MustSucceed(read(ctx, out, framer.UnitSelection{})))).
				To(HaveExactElements(about(20), about(2*barInPSI)))
		})

		It("Should give a calculation in the unit that the reader names", func(
			ctx SpecContext,
		) {
			out := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
			applyTo(ctx, out, channel.NewSetUnitAction(
				channel.SetUnitPayload{Unit: "psi"},
			))
			Expect(values(MustSucceed(read(ctx, out, framer.UnitSelection{
				Texts: map[channel.Key]string{out: "bar"},
			})))).To(HaveExactElements(about(20/barInPSI), about(2)))
		})

		It("Should fail a calculation of samples that do not convert", func(
			ctx SpecContext,
		) {
			write(ctx, 3, 5, "V")
			out := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
			Expect(read(ctx, out, framer.UnitSelection{})).Error().To(MatchError(
				ContainSubstring(
					"channel %s (%d) has samples in V, which do not convert to psi",
					ch.Handle, ch.Key(),
				),
			))
		})
	})

	Describe("Streamer", func() {
		It(
			"Should give live samples in the unit of the channel",
			func(ctx SpecContext) {
				next := stream(ctx, ch.Key(), framer.UnitSelection{})
				write(ctx, 1, 1, "bar")
				s := next()
				Expect(s.Unmarshal[float64]()).To(HaveExactElements(about(barInPSI)))
				Expect(s.Unit).To(BeZero())
			},
		)

		It("Should calculate from live samples in the unit of the channel", func(
			ctx SpecContext,
		) {
			output := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
			next := stream(ctx, output, framer.UnitSelection{})
			write(ctx, 1, 1, "bar")
			Expect(next().Unmarshal[float64]()).
				To(HaveExactElements(about(2 * barInPSI)))
		})

		It("Should calculate into the unit that the output gets while it is streamed",
			func(ctx SpecContext) {
				output := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
				next := stream(ctx, output, framer.UnitSelection{})
				write(ctx, 1, 1, "")
				Expect(next().Unit).To(BeZero())
				applyTo(ctx, output, channel.NewSetUnitAction(
					channel.SetUnitPayload{Unit: "psi"},
				))
				second := telem.TimeStamp(1)
				Eventually(func(g Gomega) {
					second++
					write(ctx, second, 1, "")
					g.Expect(next().Unit).To(Equal(uint16(firstPSI)))
				}).Should(Succeed())
			})

		It("Should keep the units of an open reader and an open writer when the "+
			"channel gets another one", func(ctx SpecContext) {
			ch = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			next := stream(ctx, ch.Key(), in("psi"))
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Units:          map[channel.Key]string{ch.Key(): "bar"},
				Start:          telem.SecondTS,
			}))
			writeOne := func(second telem.TimeStamp) {
				GinkgoHelper()
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(second),
						telem.NewSeriesV(1.0),
					},
				))).To(BeTrue())
				Expect(next().Unmarshal[float64]()).
					To(HaveExactElements(about(barInPSI)))
			}
			writeOne(1)
			apply(ctx, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "kPa"}))
			writeOne(2)
			Expect(w.Close()).To(Succeed())
			Expect(values(MustSucceed(read(ctx, ch.Key(), framer.UnitSelection{})))).
				To(HaveExactElements(about(100), about(100)))
		})
	})

	Describe("Calculations of one channel in two units", func() {
		var inPSI, inBar channel.Key
		// double creates the channel with dataType, in bar after psi, and a calculation
		// in each unit that doubles it.
		double := func(ctx context.Context, dataType telem.DataType) {
			GinkgoHelper()
			ch = channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: dataType,
				Units:    units{0: "psi", 1: "bar"},
				Unit:     1,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			expression := fmt.Sprintf("return %s * 2", ch.Handle)
			inPSI = calculate(ctx, expression, channel.UnitUse{Channel: ch.Key()})
			inBar = calculate(ctx, expression)
		}

		It("Should give each stored result from samples in its unit", func(
			ctx SpecContext,
		) {
			double(ctx, telem.Float64T)
			write(ctx, 1, 10, "psi")
			write(ctx, 2, 1, "bar")
			iter := MustSucceed(svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{inPSI, inBar},
				Bounds: telem.TimeRangeMax,
			}))
			psi, bar := []telem.Series{}, []telem.Series{}
			for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
				psi = append(psi, iter.Value().Get(inPSI).Series...)
				bar = append(bar, iter.Value().Get(inBar).Series...)
			}
			Expect(iter.Close()).To(Succeed())
			Expect(values(psi)).To(HaveExactElements(about(20), about(2*barInPSI)))
			Expect(values(bar)).To(HaveExactElements(about(20/barInPSI), about(2)))
		})

		It("Should give each latest result from samples in its unit", func(
			ctx SpecContext,
		) {
			double(ctx, telem.Float64T)
			write(ctx, 1, 10, "psi")
			write(ctx, 2, 1, "bar")
			iter := MustSucceed(svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:      channel.Keys{inPSI, inBar},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 1,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(framer.IteratorAutoSpan)).To(BeTrue())
			latest := iter.Value()
			Expect(iter.Close()).To(Succeed())
			Expect(values(latest.Get(inPSI).Series)).
				To(HaveExactElements(about(2 * barInPSI)))
			Expect(values(latest.Get(inBar).Series)).To(HaveExactElements(about(2)))
		})

		It("Should keep the fractions of whole numbers that it converts", func(
			ctx SpecContext,
		) {
			double(ctx, telem.Int16T)
			next := stream(ctx, inPSI, framer.UnitSelection{})
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.SecondTS,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1),
					telem.NewSeriesV[int16](1),
				},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Expect(next().Unmarshal[float64]()).
				To(HaveExactElements(about(2 * barInPSI)))
			Expect(values(MustSucceed(read(ctx, inPSI, framer.UnitSelection{})))).
				To(HaveExactElements(about(2 * barInPSI)))
		})

		It("Should give each live result from samples in its unit", func(
			ctx SpecContext,
		) {
			double(ctx, telem.Float64T)
			nextPSI := stream(ctx, inPSI, framer.UnitSelection{})
			nextBar := stream(ctx, inBar, framer.UnitSelection{})
			write(ctx, 1, 1, "bar")
			Expect(nextPSI().Unmarshal[float64]()).
				To(HaveExactElements(about(2 * barInPSI)))
			Expect(nextBar().Unmarshal[float64]()).To(HaveExactElements(about(2)))
		})

		It("Should read a live input in the unit that the calculation gets while it "+
			"is streamed", func(ctx SpecContext) {
			double(ctx, telem.Float64T)
			next := stream(ctx, inBar, framer.UnitSelection{})
			write(ctx, 1, 1, "bar")
			Expect(next().Unmarshal[float64]()).To(HaveExactElements(about(2)))
			change(ctx, inBar, func(calc *calculation.Calculation) {
				calc.Units = []channel.UnitUse{{Channel: ch.Key()}}
			})
			second := telem.TimeStamp(1)
			Eventually(func(g Gomega) {
				second++
				write(ctx, second, 1, "bar")
				g.Expect(next().Unmarshal[float64]()).
					To(HaveExactElements(about(2 * barInPSI)))
			}).Should(Succeed())
		})

		It("Should keep a running result when its input gets its first unit", func(
			ctx SpecContext,
		) {
			ch = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			highest := calculateWith(ctx, calctestutil.Calculation{
				Expression: "return " + ch.Handle,
				Operations: []calculation.Operation{{Variant: calculation.MaxOperation{
					Window: calculation.Window{Duration: new(telem.Hour)},
				}}},
			})
			later := calculate(ctx, fmt.Sprintf("return %s * 2", ch.Handle))
			nextHighest := stream(ctx, highest, framer.UnitSelection{})
			nextLater := stream(ctx, later, framer.UnitSelection{})
			write(ctx, 1, 10, "")
			Expect(nextHighest().Unmarshal[float64]()).To(HaveExactElements(10.0))
			Expect(nextLater().Unmarshal[float64]()).To(HaveExactElements(20.0))
			apply(ctx, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}))
			// The other calculation changes after the unit, so its result shows that
			// the running calculations took the unit.
			change(ctx, later, func(calc *calculation.Calculation) {
				calc.Expression = fmt.Sprintf("return %s * 3", ch.Handle)
			})
			second := telem.TimeStamp(1)
			Eventually(func(g Gomega) {
				second++
				write(ctx, second, 1, "psi")
				Expect(nextHighest().Unmarshal[float64]()).To(HaveExactElements(10.0))
				g.Expect(nextLater().Unmarshal[float64]()).To(HaveExactElements(3.0))
			}).Should(Succeed())
		})
	})

	Describe("An older copy of a channel", func() {
		// putBack creates the channel with no unit, stores a sample in bar, and then
		// puts back the record from before bar, as a restore of only the metadata does.
		putBack := func(ctx context.Context) {
			GinkgoHelper()
			ch = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			before := retrieve(ctx)
			apply(ctx, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "bar"}))
			write(ctx, 1, 1, "bar")
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](n.DB).
				Set(ctx, &before)).To(Succeed())
		}

		It("Should not read the stored samples in another unit", func(ctx SpecContext) {
			putBack(ctx)
			apply(ctx, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "kPa"}))
			stored := MustSucceed(read(ctx, ch.Key(), framer.UnitSelection{}))
			Expect(stored).To(HaveExactElements(
				HaveField("Unit", Not(BeEquivalentTo(retrieve(ctx).Unit))),
			))
			Expect(values(stored)).To(HaveExactElements(1.0))
		})

		It("Should read the stored samples again once it has their unit", func(
			ctx SpecContext,
		) {
			putBack(ctx)
			apply(ctx, channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "bar"}))
			stored := MustSucceed(read(ctx, ch.Key(), in("kPa")))
			Expect(values(stored)).To(HaveExactElements(about(100)))
		})
	})

	Describe("FixUnits", func() {
		It(
			"Should give the same numbers after the label of the unit is corrected",
			func(
				ctx SpecContext,
			) {
				write(ctx, 1, 1, "")
				fixed := MustSucceed(svc.FixUnits(
					ctx,
					framer.UnitSelection{},
					channel.Keys{ch.Key()},
				))
				Expect(fixed.Keys).To(Equal(map[channel.Key]uint16{ch.Key(): 0}))
				apply(ctx, label(channel.UnlabeledUnit, "bar"))
				Expect(values(MustSucceed(read(ctx, ch.Key(), fixed)))).
					To(HaveExactElements(1.0))
				Expect(values(MustSucceed(read(ctx, ch.Key(), in("psi"))))).
					To(HaveExactElements(about(barInPSI)))
			},
		)

		It("Should keep a unit that the channel never had as text", func(
			ctx SpecContext,
		) {
			fixed := MustSucceed(svc.FixUnits(ctx, in("KPA"), channel.Keys{ch.Key()}))
			Expect(fixed.Texts).To(Equal(map[channel.Key]string{ch.Key(): "kPa"}))
			Expect(fixed.Keys).To(BeEmpty())
		})

		It("Should refuse a unit with no text", func(ctx SpecContext) {
			Expect(svc.FixUnits(ctx, in(" "), channel.Keys{ch.Key()})).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("MixedUnits", func() {
		all := []telem.TimeRange{telem.TimeRangeMax}

		It("Should return the units of stored samples that do not convert", func(
			ctx SpecContext,
		) {
			write(ctx, 1, 1, "psi")
			write(ctx, 5, 2, "V")
			stored := retrieve(ctx)
			mixed := func(ranges ...telem.TimeRange) []string {
				GinkgoHelper()
				return MustSucceed(
					svc.MixedUnits(ctx, framer.UnitSelection{}, stored, ranges),
				)
			}
			Expect(mixed(all...)).To(HaveExactElements("psi", "V"))
			Expect(mixed(telem.NewRangeSeconds(0, 3))).To(BeEmpty())
		})

		It("Should check a virtual channel in the unit that it has", func(
			ctx SpecContext,
		) {
			ch.Virtual = true
			Expect(svc.MixedUnits(ctx, in("V"), ch, all)).
				To(HaveExactElements("V", "psi"))
			Expect(svc.MixedUnits(ctx, in("bar"), ch, all)).To(BeEmpty())
		})

		It("Should return none for a channel with no units", func(ctx SpecContext) {
			ch.Units = nil
			Expect(svc.MixedUnits(ctx, in("V"), ch, all)).To(BeEmpty())
		})

		It("Should refuse a unit with no text", func(ctx SpecContext) {
			Expect(svc.MixedUnits(ctx, in(" "), ch, all)).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("NewUnitReader", func() {
		It(
			"Should convert a frame into the unit of its channel",
			func(ctx SpecContext) {
				write(ctx, 1, 1, "bar")
				r := MustSucceed(svc.NewUnitReader(
					ctx,
					framer.UnitSelection{},
					channel.Keys{ch.Key()},
				))
				s := telem.NewSeriesV(2.0)
				s.Unit = uint16(laterBar)
				fr := MustSucceed(r.Convert(ctx, frame.NewUnary(ch.Key(), s)))
				Expect(fr.Get(ch.Key()).Series[0].Unmarshal[float64]()).
					To(HaveExactElements(about(2 * barInPSI)))
			},
		)
	})
})
