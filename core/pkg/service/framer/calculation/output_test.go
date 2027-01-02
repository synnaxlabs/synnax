// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// column is what one write holds for an input. It has no stamps for a virtual input, or
// for one whose clock another column carries.
type column struct {
	input  int
	stamps telem.Series
	data   telem.Series
}

// pattern is a set of inputs, the calculations of them, and what writes to the inputs
// give.
type pattern struct {
	inputs   int
	dataType telem.DataType
	virtual  bool
	// apart puts each input in a time group of its own and makes the first one the
	// primary of each calculation.
	apart bool
	// expressions can name each input, and then each output before their own.
	expressions []string
	// streamed is the first output that the stream holds.
	streamed int
	writes   [][]column
	// want holds the samples of each streamed output, in the one frame that the writes
	// give.
	want []telem.Series
}

func floats(samples ...float32) telem.Series { return telem.NewSeriesV(samples...) }

func seconds(stamps ...telem.TimeStamp) telem.Series {
	return telem.NewSeriesSecondsTSV(stamps...)
}

// create creates the inputs of p.
func (p pattern) create(ctx context.Context) []channel.Channel {
	GinkgoHelper()
	if p.virtual {
		return virtuals(ctx, p.dataType, p.inputs)
	}
	inputs := make([]channel.Channel, p.inputs)
	for i := range inputs {
		inputs[i] = stored(ctx, p.dataType)
	}
	return inputs
}

// writeColumns writes one frame of columns to inputs.
func (s source) writeColumns(inputs []channel.Channel, columns ...column) {
	GinkgoHelper()
	var (
		keys   channel.Keys
		series []telem.Series
	)
	for _, c := range columns {
		key := inputs[c.input].Key()
		if c.stamps.Len() > 0 {
			keys, series = append(keys, s.Clocks()[key]), append(series, c.stamps)
		}
		keys, series = append(keys, key), append(series, c.data)
	}
	Expect(s.Write(frame.NewMulti(keys, series))).To(BeTrue())
}

// hundred are 100 samples that start at the sample 0, each more than the one before by
// step, and their stamps.
func hundred(step float32) (stamps, samples telem.Series) {
	var (
		at     = make([]telem.TimeStamp, 100)
		values = make([]float32, 100)
	)
	for i := range at {
		at[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, float32(i)*step
	}
	return telem.NewSeries(at), telem.NewSeries(values)
}

var _ = Describe("Output", func() {
	firstStamps, firstSamples := hundred(1)
	_, firstSums := hundred(2)

	DescribeTable("Should give one frame", func(ctx SpecContext, p pattern) {
		inputs := p.create(ctx)
		var (
			groups  []channel.Keys
			primary *channel.Key
			named   = inputs
		)
		if p.apart {
			primary = new(inputs[0].Key())
			for _, input := range inputs {
				groups = append(groups, channel.Keys{input.Key()})
			}
		}
		for _, expression := range p.expressions {
			named = append(named, calculateWith(ctx, calctestutil.Calculation{
				Expression: "return " + expr(expression, named...),
				Primary:    primary,
			}))
		}
		outputs := named[len(inputs):]
		openRequest(ctx, live, outputs...)
		w := openSource(ctx, inputs, groups...)
		out := openStream(outputs[p.streamed:]...)
		for _, columns := range p.writes {
			w.writeColumns(inputs, columns...)
		}
		fr := out.next()
		var keys []any
		switch {
		case p.virtual:
		case p.apart, len(inputs) == 1:
			keys = append(keys, w.Clocks()[inputs[0].Key()])
		default:
			// With several inputs and no primary, an output has its own clock.
			keys = append(keys, Satisfy(compiler.IsOwnClock))
		}
		for i, output := range outputs[p.streamed:] {
			keys = append(keys, output.Key())
			Expect(fr.Get(output.Key()).Series).
				To(ConsistOf(MatchSeriesData(p.want[i])))
		}
		Expect(fr.KeysSlice()).To(ConsistOf(keys...))
		Consistently(out.out, 10*time.Millisecond).ShouldNot(Receive())
	},
		Entry("for a virtual input", pattern{
			inputs:      1,
			dataType:    telem.Int64T,
			virtual:     true,
			expressions: []string{"%[1]s * 2"},
			writes:      [][]column{{{data: ints(1, 2)}}},
			want:        []telem.Series{ints(2, 4)},
		}),
		Entry("for two virtual inputs in one write", pattern{
			inputs:      2,
			dataType:    telem.Int64T,
			virtual:     true,
			expressions: []string{"%[1]s * %[2]s"},
			writes:      [][]column{{{data: ints(1, 2)}, {input: 1, data: ints(2, 4)}}},
			want:        []telem.Series{ints(2, 8)},
		}),
		Entry("for two virtual inputs in two writes", pattern{
			inputs:      2,
			dataType:    telem.Int64T,
			virtual:     true,
			expressions: []string{"%[1]s * %[2]s"},
			writes: [][]column{
				{{data: ints(1, 2)}},
				{{input: 1, data: ints(2, 4)}},
			},
			want: []telem.Series{ints(2, 8)},
		}),
		Entry("for a stored input", pattern{
			inputs:      1,
			dataType:    telem.Int64T,
			expressions: []string{"%[1]s * 2"},
			writes:      [][]column{{{stamps: seconds(1, 2), data: ints(1, 2)}}},
			want:        []telem.Series{ints(2, 4)},
		}),
		Entry("for two stored inputs on one clock", pattern{
			inputs:      2,
			dataType:    telem.Float32T,
			expressions: []string{"%[1]s * %[2]s"},
			writes: [][]column{{
				{stamps: seconds(1, 2), data: floats(1, 2)},
				{input: 1, data: floats(2, 4)},
			}},
			want: []telem.Series{floats(2, 8)},
		}),
		Entry("with an output for each sample of the first frame", pattern{
			inputs:      2,
			dataType:    telem.Float32T,
			expressions: []string{"%[1]s + %[2]s"},
			writes: [][]column{{
				{stamps: firstStamps, data: firstSamples},
				{input: 1, data: firstSamples},
			}},
			want: []telem.Series{firstSums},
		}),
		Entry("for two clocks", pattern{
			inputs:      2,
			dataType:    telem.Float32T,
			apart:       true,
			expressions: []string{"%[1]s * %[2]s"},
			writes: [][]column{{
				{stamps: seconds(1, 2), data: floats(1, 2)},
				{
					input: 1,
					stamps: telem.NewSeriesV(
						500*telem.MillisecondTS,
						1500*telem.MillisecondTS,
					),
					data: floats(2, 4),
				},
			}},
			want: []telem.Series{floats(2, 8)},
		}),
		// A live join waits for no input, so the input other than the primary writes
		// first. At 3 s and 4 s, it holds its sample at 2 s.
		Entry("for two clocks in two writes", pattern{
			inputs:      2,
			dataType:    telem.Float32T,
			apart:       true,
			expressions: []string{"%[1]s * %[2]s"},
			writes: [][]column{
				{{input: 1, stamps: seconds(1, 2), data: floats(2, 4)}},
				{{stamps: seconds(3, 4), data: floats(2, 4)}},
			},
			want: []telem.Series{floats(8, 16)},
		}),
		// The group streams the inputs once its streamer acks, and its join loads the
		// stored samples of the second input at its first step. These samples arrive
		// between the two, so the join gets them from the load and from the stream, and
		// keeps each once.
		Entry("for an input written before the first step", pattern{
			inputs:      2,
			dataType:    telem.Float32T,
			apart:       true,
			expressions: []string{"%[1]s * %[2]s"},
			writes: [][]column{
				{{input: 1, stamps: seconds(1, 2), data: floats(3, 5)}},
				{{stamps: seconds(2, 3), data: floats(2, 4)}},
			},
			want: []telem.Series{floats(10, 20)},
		}),
		Entry("for a calculation and a reader of it", pattern{
			inputs:      1,
			dataType:    telem.Int64T,
			virtual:     true,
			expressions: []string{"%[1]s * 2", "%[2]s * 2"},
			writes:      [][]column{{{data: ints(1, 2)}}},
			want:        []telem.Series{ints(2, 4), ints(4, 8)},
		}),
		Entry("for the reader of a calculation that is not streamed", pattern{
			inputs:      1,
			dataType:    telem.Int64T,
			virtual:     true,
			expressions: []string{"%[1]s * 2", "%[2]s * 2"},
			streamed:    1,
			writes:      [][]column{{{data: ints(1, 2)}}},
			want:        []telem.Series{ints(4, 8)},
		}),
	)

	It("Should give one output for a frame that two calculations it reads share", func(
		ctx SpecContext,
	) {
		inputs := virtuals(ctx, telem.Int64T, 5)
		sums := []channel.Channel{
			calculate(ctx, "return %s + %s", inputs[:2]...),
			calculate(ctx, "return %s + %s + %s", inputs[2:]...),
		}
		total := calculate(ctx, "return %s + %s", sums...)
		openRequest(ctx, live, sums[0], sums[1], total)
		w := openSource(ctx, inputs)
		out := openStream(total)
		for _, v := range []int64{1, 10} {
			columns := make([]column, len(inputs))
			for i := range columns {
				columns[i] = column{input: i, data: ints(v)}
			}
			w.writeColumns(inputs, columns...)
			out.expect(total, ints(5*v))
			Consistently(out.out, 100*time.Millisecond).ShouldNot(Receive())
		}
	})

	It("Should give an output for each sample of two inputs in one time group", func(
		ctx SpecContext,
	) {
		inputs := []channel.Channel{
			stored(ctx, telem.Float32T),
			stored(ctx, telem.Float32T),
		}
		output := calculate(ctx, "return %s - %s", inputs...)
		settle(ctx)
		out := openStream(output)
		openRequest(ctx, live, output)
		w := openSource(ctx, inputs, channel.KeysFromChannels(inputs))
		Expect(w.Clocks()[inputs[1].Key()]).To(Equal(w.Clocks()[inputs[0].Key()]))
		for first := telem.TimeStamp(1); first < 7; first += 3 {
			v, stamps := float32(first), seconds(first, first+1, first+2)
			w.writeColumns(
				inputs,
				column{stamps: stamps, data: floats(10*v, 10*v+10, 10*v+20)},
				column{input: 1, data: floats(v, v+1, v+2)},
			)
			fr := out.expect(output, floats(9*v, 9*v+9, 9*v+18))
			Expect(fr.TimeOf(output.Key()).Series).
				To(ConsistOf(MatchSeriesData(stamps)))
		}
	})

	Describe("Units", func() {
		// label gives ch the unit, and tells the calculations as the Core does.
		label := func(ctx context.Context, ch channel.Channel, unit string) {
			GinkgoHelper()
			commit(ctx, func(tx gorp.Tx) error {
				var stored channel.Channel
				if err := svcs.Channel.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Entry(&stored).
					Exec(ctx, tx); err != nil {
					return err
				}
				if _, err := svcs.Channel.NewWriter(tx).Apply(
					ctx,
					ch.Key(),
					channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: unit}),
				); err != nil {
					return err
				}
				return svcs.Calculation.AdoptUnits(
					ctx,
					tx,
					map[channel.Key]channel.UnitLabel{
						ch.Key(): {Old: stored.Units[0], New: unit},
					},
					nil,
				)
			})
		}

		// move gives ch another unit, and tells the calculations as the Core does.
		move := func(ctx context.Context, ch channel.Channel, old, unit string) {
			GinkgoHelper()
			commit(ctx, func(tx gorp.Tx) error {
				if _, err := svcs.Channel.NewWriter(tx).Apply(ctx, ch.Key(),
					channel.NewSetUnitAction(channel.SetUnitPayload{Unit: unit}),
				); err != nil {
					return err
				}
				return svcs.Calculation.KeepUnits(ctx, tx, ch.Key(),
					channel.UnitMove{Old: old, New: unit}, nil)
			})
		}

		// inPSI returns a channel in psi that a calculation of input writes.
		inPSI := func(ctx context.Context, input channel.Channel) channel.Channel {
			GinkgoHelper()
			output := virtual(ctx, telem.Float32T)
			label(ctx, output, "psi")
			save(ctx, output, "return %s", input)
			return output
		}

		It("Should give the result in the unit of the output", func(ctx SpecContext) {
			input := virtual(ctx, telem.Float32T)
			label(ctx, input, "kPa")
			output := inPSI(ctx, input)
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{input})
			out := openStream(output)
			w.writeOnce(input, floats(0, 689.4757))
			out.expect(output, floats(0, 100))
		})

		It(
			"Should give a temperature in the unit of the output",
			func(ctx SpecContext) {
				input, output := virtual(
					ctx,
					telem.Float32T,
				), virtual(
					ctx,
					telem.Float32T,
				)
				label(ctx, input, "degC")
				label(ctx, output, "degF")
				save(ctx, output, "return %s", input)
				openRequest(ctx, live, output)
				w := openSource(ctx, []channel.Channel{input})
				out := openStream(output)
				w.writeOnce(input, floats(-10, 25))
				out.expect(output, floats(14, 77))
			},
		)

		It("Should keep the result when the output gets its first unit", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, telem.Float32T)
			label(ctx, input, "psi")
			output := calculate(ctx, "return %s * 6.895", input)
			reader := calculate(ctx, "return %s + 1.0", output)
			openRequest(ctx, live, output, reader)
			w := openSource(ctx, []channel.Channel{input})
			out, read := openStream(output), openStream(reader)
			w.writeOnce(input, floats(100))
			out.expect(output, floats(689.5))
			read.expect(reader, floats(690.5))
			label(ctx, output, "kPa")
			settle(ctx)
			w.writeOnce(input, floats(100))
			out.expect(output, floats(689.5))
			read.expect(reader, floats(690.5))
		})

		It("Should follow a corrected unit of the output while it runs", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, telem.Float32T)
			label(ctx, input, "psi")
			output := inPSI(ctx, input)
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{input})
			out := openStream(output)
			w.writeOnce(input, floats(100))
			out.expect(output, floats(100))
			label(ctx, output, "kPa")
			settle(ctx)
			w.writeOnce(input, floats(100))
			out.expect(output, floats(689.4757))
		})

		It("Should keep its state and result when its channels change units", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, telem.Float32T)
			label(ctx, input, "psi")
			output := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s + 100psi", input),
				Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{}}},
			})
			label(ctx, output, "psi")
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{input})
			out := openStream(output)
			w.writeOnce(input, floats(100))
			out.expect(output, floats(200))

			By("Moving the output, with the calculation as it is")
			move(ctx, output, "psi", "bar")
			settle(ctx)
			inBar := openStream(output)
			w.writeOnce(input, floats(0))
			out.expect(output, floats(200))
			inBar.expect(output, floats(13.789515))

			By("Moving the input, with samples in its new unit")
			move(ctx, input, "psi", "bar")
			settle(ctx)
			w = openSource(ctx, []channel.Channel{input})
			w.writeOnce(input, floats(10))
			out.expect(output, floats(245.03773))
			inBar.expect(output, floats(16.894757))
		})

		It(
			"Should give the unit that it was written in when it starts after its output "+
				"gets another",
			func(ctx SpecContext) {
				input := virtual(ctx, telem.Float32T)
				label(ctx, input, "psi")
				output := calculate(ctx, "return %s", input)
				label(ctx, output, "psi")
				move(ctx, output, "psi", "bar")
				settle(ctx)
				openRequest(ctx, live, output)
				w := openSource(ctx, []channel.Channel{input})
				out := openStream(output)
				w.writeOnce(input, floats(100))
				out.expect(output, floats(6.8947573))
			},
		)

		It("Should run on when an input takes a type that it refuses", func(
			ctx SpecContext,
		) {
			input := virtual(ctx, telem.Int16T)
			output := calculate(ctx, "x i16 := %s\nreturn x", input)
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{input})
			out := openStream(output)
			w.writeOnce(input, telem.NewSeriesV[int16](3))
			out.expect(output, telem.NewSeriesV[int16](3))
			commit(ctx, func(tx gorp.Tx) error {
				_, err := svcs.Channel.NewWriter(tx).Apply(ctx, input.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path: []string{"data_type"}, Value: telem.Float64T,
					}))
				return err
			})
			settle(ctx)
			w = openSource(ctx, []channel.Channel{input})
			w.writeOnce(input, telem.NewSeriesV[float64](7.5))
			out.expect(output, telem.NewSeriesV[int16](7))
		})

		It("Should follow a label of an input while it runs", func(ctx SpecContext) {
			input := virtual(ctx, telem.Float32T)
			label(ctx, input, "psi")
			output := calculate(ctx, "return %s + 100psi", input)
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{input})
			out := openStream(output)
			w.writeOnce(input, floats(0))
			out.expect(output, floats(100))
			label(ctx, input, "kPa")
			settle(ctx)
			w.writeOnce(input, floats(0))
			out.expect(output, floats(689.4757))
		})
	})

	It("Should take the clock and stamps of its stored primary", func(
		ctx SpecContext,
	) {
		inputs := []channel.Channel{
			stored(ctx, telem.Float32T),
			stored(ctx, telem.Float32T),
		}
		output := calculateWith(ctx, calctestutil.Calculation{
			Expression: expr("return %s * %s", inputs...),
			Primary:    new(inputs[0].Key()),
		})
		openRequest(ctx, live, output)
		w := openSource(
			ctx,
			inputs,
			channel.Keys{inputs[0].Key()},
			channel.Keys{inputs[1].Key()},
		)
		frames := openStream(output, inputs[0])
		w.writeColumns(
			inputs,
			column{stamps: seconds(1, 2, 3), data: floats(1, 2, 3)},
			column{input: 1, stamps: seconds(2, 3), data: floats(2, 4)},
		)
		var primary, out framer.Frame
		for out.Empty() || primary.Empty() {
			if fr := frames.next(); fr.Get(output.Key()).Len() > 0 {
				out = fr
			} else {
				primary = fr
			}
		}
		clock := w.Clocks()[inputs[0].Key()]
		Expect(primary.KeysSlice()).To(ConsistOf(clock, inputs[0].Key()))
		Expect(out.KeysSlice()).To(ConsistOf(output.Key(), clock))
		// The output starts at the primary's second sample.
		alignment := primary.Get(clock).Series[0].Alignment.AddSamples(1)
		for key, want := range map[channel.Key]telem.Series{
			output.Key(): floats(4, 12),
			clock:        seconds(2, 3),
		} {
			Expect(out.Get(key).Series).To(ConsistOf(SatisfyAll(
				MatchSeriesData(want),
				HaveField("Clock", uint32(clock)),
				HaveField("Alignment", alignment),
			)))
		}
	})

	It("Should keep the state of a calculation when a request replaces it with one "+
		"that reads it", func(ctx SpecContext) {
		base := virtual(ctx, telem.Int64T)
		peak := calculateWith(ctx, calctestutil.Calculation{
			Expression: expr("return %s", base),
			Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{}}},
		})
		doubled := calculate(ctx, "return %s * 2", peak)
		rm := openRequest(ctx, live, peak)
		w := openSource(ctx, []channel.Channel{base})
		out := openStream(peak, doubled)
		w.writeOnce(base, ints(10))
		out.expect(peak, ints(10))
		Expect(rm.Set(ctx, channel.Keys{doubled.Key()})).To(Succeed())
		w.writeOnce(base, ints(5))
		out.expect(doubled, ints(20))
	})

	maximum := func(window telem.TimeSpan) []calcsvc.Operation {
		return []calcsvc.Operation{{Variant: calcsvc.MaxOperation{
			Window: calcsvc.Window{Duration: new(window)},
		}}}
	}

	DescribeTable("Should follow an edit, while it is live, of", func(
		ctx SpecContext,
		path string,
		value func(b channel.Key) any,
		want float64,
	) {
		a, b := stored(ctx, telem.Float64T), stored(ctx, telem.Float64T)
		output := calculateWith(ctx, calctestutil.Calculation{
			Expression: expr("return %s + %s", a, b),
			Operations: maximum(telem.Hour),
			Primary:    new(a.Key()),
		})
		storeAt(ctx, b, 1, 1.0)
		settle(ctx)
		out := openStream(output)
		openRequest(ctx, live, output)
		storeAt(ctx, a, 2, 5.0)
		out.expect(output, telem.NewSeriesV(6.0))
		calcs := MustSucceed(svcs.Calculation.Outputs(ctx, dist.DB, output.Key()))
		commit(ctx, func(tx gorp.Tx) error {
			_, err := svcs.Calculation.NewWriter(tx).Apply(
				ctx,
				calcs[output.Key()].Key,
				calcsvc.NewSetAction(calcsvc.SetPayload{
					Path: []string{path}, Value: value(b.Key()),
				}),
			)
			return err
		})
		settle(ctx)
		storeAt(ctx, b, 3, 2.0)
		storeAt(ctx, a, 4, 1.0)
		out.expect(output, telem.NewSeriesV(want))
	},
		Entry("its operation", "operations", func(channel.Key) any {
			return []calcsvc.Operation{{Variant: calcsvc.MinOperation{}}}
		}, 3.0),
		Entry("the window of its operation", "operations", func(channel.Key) any {
			return maximum(telem.Second)
		}, 3.0),
		Entry("its primary", "primary", func(b channel.Key) any { return b }, 7.0),
	)

	// label gives the unit of the new samples of ch the text unit.
	label := func(ctx SpecContext, ch channel.Channel, unit string) {
		GinkgoHelper()
		commit(ctx, func(tx gorp.Tx) error {
			_, err := svcs.Channel.NewWriter(tx).Apply(ctx, ch.Key(),
				channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: unit}))
			return err
		})
		settle(ctx)
	}

	DescribeTable(
		"Should follow the corrected unit of an input, while it is live,",
		func(
			ctx SpecContext,
			read func(ctx SpecContext, base channel.Channel) channel.Channel,
			corrected float64,
		) {
			base := virtual(ctx, telem.Float64T)
			label(ctx, base, "psi")
			input := read(ctx, base)
			high := calculate(ctx, "if %s > 50psi { return 1.0 } return 0.0", input)
			openRequest(ctx, live, high)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(high)
			w.writeOnce(base, telem.NewSeriesV(100.0))
			out.expect(high, telem.NewSeriesV(1.0))
			label(ctx, input, "kPa")
			w.writeOnce(base, telem.NewSeriesV(100.0))
			out.expect(high, telem.NewSeriesV(corrected))
		},
		Entry("a channel that a device writes, whose numbers stay",
			func(_ SpecContext, base channel.Channel) channel.Channel { return base },
			0.0,
		),
		Entry("the output of another calculation, which converts to it",
			func(ctx SpecContext, base channel.Channel) channel.Channel {
				output := calculate(ctx, "return %s", base)
				label(ctx, output, "psi")
				return output
			},
			1.0,
		),
	)

	It("Should follow the corrected unit of a stored input, while it is live", func(
		ctx SpecContext,
	) {
		base := stored(ctx, telem.Float64T)
		label(ctx, base, "psi")
		high := calculate(ctx, "if %s > 50psi { return 1.0 } return 0.0", base)
		openRequest(ctx, live, high)
		out := openStream(high)
		storeAt(ctx, base, 1, 100.0)
		out.expect(high, telem.NewSeriesV(1.0))
		label(ctx, base, "kPa")
		storeAt(ctx, base, 2, 100.0)
		out.expect(high, telem.NewSeriesV(0.0))
	})

	DescribeTable(
		"Should keep the state of a calculation, while it is live, when a unit "+
			"changes nothing in it",
		func(ctx SpecContext, labels ...string) {
			base := virtual(ctx, telem.Int64T)
			peak := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s", base),
				Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{}}},
			})
			openRequest(ctx, live, peak)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(peak)
			w.writeOnce(base, ints(10))
			out.expect(peak, ints(10))
			for _, unit := range labels {
				label(ctx, base, unit)
			}
			w.writeOnce(base, ints(5))
			out.expect(peak, ints(10))
		},
		Entry("as the first one of its input", "psi"),
		Entry("as a corrected one of its input", "psi", "bar"),
	)

	It("Should follow an edit of its primary between inputs with no stamps", func(
		ctx SpecContext,
	) {
		inputs := virtuals(ctx, telem.Int64T, 2)
		output := calculateWith(ctx, calctestutil.Calculation{
			Expression: expr("return %s + %s", inputs[0], inputs[1]),
			Primary:    new(inputs[0].Key()),
		})
		openRequest(ctx, live, output)
		w := openSource(ctx, inputs)
		out := openStream(output)
		w.writeOnce(inputs[1], ints(10))
		w.writeOnce(inputs[0], ints(1))
		out.expect(output, ints(11))
		calcs := MustSucceed(svcs.Calculation.Outputs(ctx, dist.DB, output.Key()))
		commit(ctx, func(tx gorp.Tx) error {
			_, err := svcs.Calculation.NewWriter(tx).Apply(
				ctx,
				calcs[output.Key()].Key,
				calcsvc.NewSetAction(calcsvc.SetPayload{
					Path: []string{"primary"}, Value: inputs[1].Key(),
				}),
			)
			return err
		})
		settle(ctx)
		w.writeOnce(inputs[0], ints(2))
		w.writeOnce(inputs[1], ints(20))
		out.expect(output, ints(22))
	})

	DescribeTable("Should clear a maximum at a sample of its reset channel", func(
		ctx SpecContext,
		off, on telem.Series,
		reset func(ctx context.Context, signal channel.Channel) channel.Channel,
	) {
		inputs := []channel.Channel{
			virtual(ctx, telem.Int64T),
			virtual(ctx, off.DataType),
		}
		output := calculateWith(ctx, calctestutil.Calculation{
			Expression: expr("return %s", inputs[0]),
			Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{
				Window: calcsvc.Window{Reset: new(reset(ctx, inputs[1]).Key())},
			}}},
		})
		openRequest(ctx, live, output)
		w := openSource(ctx, inputs)
		out := openStream(output)
		w.writeColumns(
			inputs,
			column{data: ints(10, 20, 30)},
			column{input: 1, data: off},
		)
		out.expect(output, ints(30))
		w.writeColumns(inputs, column{data: ints(5, 7)}, column{input: 1, data: on})
		out.expect(output, ints(7))
	},
		Entry(
			"that is virtual",
			telem.NewSeriesV(false, false, false),
			telem.NewSeriesV(true, false),
			func(_ context.Context, signal channel.Channel) channel.Channel {
				return signal
			},
		),
		Entry(
			"that is calculated",
			telem.NewSeriesV[uint8](0, 0, 0),
			telem.NewSeriesV[uint8](1, 0),
			func(ctx context.Context, signal channel.Channel) channel.Channel {
				return calculate(ctx, "return %s != 0", signal)
			},
		),
	)

	Describe("Data type changes", func() {
		// The writer opens again after the change: an open writer keeps the data type
		// that it opened with.
		DescribeTable("Should compile a calculation again when its input changes type",
			func(
				ctx SpecContext,
				expression string,
				before, want telem.Series,
			) {
				input := virtual(ctx, telem.Int64T)
				output := calculate(ctx, expression, input)
				openRequest(ctx, live, output)
				w := openSource(ctx, []channel.Channel{input})
				out := openStream(output)
				w.writeOnce(input, ints(1, 3))
				Expect(out.expect(output, before).Get(output.Key()).Series[0].DataType).
					To(Equal(output.DataType))
				commit(ctx, func(tx gorp.Tx) error {
					_, err := svcs.Channel.NewWriter(tx).Apply(
						ctx,
						input.Key(),
						channel.NewSetAction(channel.SetPayload{
							Path:  []string{"data_type"},
							Value: telem.Float32T,
						}),
					)
					return err
				})
				Eventually(func(g Gomega) {
					var now channel.Channel
					g.Expect(svcs.Channel.NewRetrieve().
						Where(channel.MatchKeys(output.Key())).
						Entry(&now).
						Exec(ctx, dist.DB)).To(Succeed())
					g.Expect(now.DataType).To(Equal(want.DataType))
				}).Should(Succeed())
				settle(ctx)
				w.Close()
				openSource(ctx, []channel.Channel{input}).
					writeOnce(input, floats(1.5, 2.5))
				Expect(out.expect(output, want).Get(output.Key()).Series[0].DataType).
					To(Equal(want.DataType))
			},
			Entry("and its output with it", "return %s * 2", ints(2, 6), floats(3, 5)),
			Entry(
				"and its output does not",
				"return %s > 2",
				telem.NewSeriesV(false, true),
				telem.NewSeriesV(false, true),
			),
		)

		// The slow input holds the samples 10, 20, and 30 from before the change.
		DescribeTable("Should start on stored samples from before the change", func(
			ctx SpecContext,
			after telem.Series,
			want float64,
		) {
			fast, slow := stored(ctx, telem.Float64T), stored(ctx, telem.Float32T)
			store(
				ctx,
				fast,
				3600*telem.MillisecondTS,
				100*telem.Millisecond,
				telem.NewSeriesV[float64](1, 2, 3, 4),
			)
			store(ctx, slow, telem.SecondTS, telem.Second, floats(10, 20, 30))
			commit(ctx, func(tx gorp.Tx) error {
				return svcs.Channel.NewWriter(tx).
					ChangeDataType(ctx, slow.Key(), telem.Float64T)
			})
			if after.Len() > 0 {
				store(ctx, slow, 4*telem.SecondTS, telem.Second, after)
			}
			output := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s + %s", fast, slow),
				Primary:    new(fast.Key()),
			})
			settle(ctx)
			out := openStream(output)
			openRequest(ctx, live, output)
			store(
				ctx,
				fast,
				4100*telem.MillisecondTS,
				telem.Second,
				telem.NewSeriesV[float64](5),
			)
			out.expect(output, telem.NewSeriesV(want))
		},
			Entry("and after it", telem.NewSeriesV(40.5), 45.5),
			Entry("and none after it", telem.Series{}, 35.0),
		)

		It("Should hold the last value of an input through its change", func(
			ctx SpecContext,
		) {
			fast, slow := stored(ctx, telem.Float64T), stored(ctx, telem.Float32T)
			output := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s + f64(%s)", fast, slow),
				Primary:    new(fast.Key()),
			})
			settle(ctx)
			out := openStream(output)
			openRequest(ctx, live, output)
			storeAt[float32](ctx, slow, 1, 30)
			storeAt(ctx, fast, 2, 1.0)
			out.expect(output, telem.NewSeriesV(31.0))
			commit(ctx, func(tx gorp.Tx) error {
				return svcs.Channel.NewWriter(tx).
					ChangeDataType(ctx, slow.Key(), telem.Float64T)
			})
			settle(ctx)
			storeAt(ctx, fast, 1000, 2.0)
			out.expect(output, telem.NewSeriesV(32.0))
		})
	})

	Describe("No primary", func() {
		// receive returns the data of the next n samples of output in out.
		receive := func(out stream, output channel.Channel, n int) []byte {
			GinkgoHelper()
			var got []byte
			for n > 0 {
				for _, s := range out.next().Get(output.Key()).Series {
					got = append(got, s.Data...)
					n -= int(s.Len())
				}
			}
			return got
		}

		It("Should give the output of a slow input after a fast one stopped, with no "+
			"further sample", func(ctx SpecContext) {
			fast, slow := stored(ctx, telem.Int64T), stored(ctx, telem.Int64T)
			output := calculate(ctx, "return %s + %s", fast, slow)
			settle(ctx)
			storeAt[int64](ctx, slow, 1, 100)
			out := openStream(output)
			openRequest(ctx, live, output)
			stopped := time.Now()
			store(
				ctx,
				fast,
				2*telem.SecondTS,
				250*telem.Millisecond,
				ints(1, 2, 3, 4, 5),
			)
			Expect(receive(out, output, 5)).
				To(Equal(ints(101, 102, 103, 104, 105).Data))
			// The fast input could still lead at this stamp, so the output waits until
			// that input has stopped.
			store(ctx, slow, 3500*telem.MillisecondTS, telem.Second, ints(200))
			Expect(receive(out, output, 1)).To(Equal(ints(205).Data))
			Expect(time.Since(stopped)).To(BeNumerically(">=", join.Stop.Duration()))
		})

		It("Should give live what history has when a calculation of slow inputs waits "+
			"for a named primary", func(ctx SpecContext) {
			inputs := []channel.Channel{
				stored(ctx, telem.Int64T),
				stored(ctx, telem.Int64T),
				stored(ctx, telem.Int64T),
			}
			trigger := inputs[2]
			sum := calculate(ctx, "return %s + %s", inputs[:2]...)
			settle(ctx)
			total := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s + %s", sum, trigger),
				Primary:    new(trigger.Key()),
			})
			settle(ctx)
			out := openStream(total)
			openRequest(ctx, live, total)
			w := openSourceWith(ctx, writer.Config{
				Start: 2 * telem.SecondTS,
				Keys:  channel.KeysFromChannels(inputs),
				TimeGroups: []channel.Keys{
					{inputs[0].Key()}, {inputs[1].Key()}, {trigger.Key()},
				},
				EnableAutoCommit: new(true),
				Sync:             new(true),
			})
			// Each sum has a series of its own, since inputs this slow have no lead.
			stamps := seconds(2, 4, 6, 8)
			w.writeColumns(
				inputs,
				column{stamps: stamps, data: ints(1, 2, 3, 4)},
				column{input: 1, stamps: stamps, data: ints(10, 20, 30, 40)},
			)
			w.writeColumns(
				inputs,
				column{input: 2, stamps: stamps, data: ints(100, 200, 300, 400)},
			)
			want := ints(111, 222, 333, 444).Data
			Expect(receive(out, total, 4)).To(Equal(want))
			w.Close()
			iter := MustSucceed(config.Iterator.Open(ctx, iterator.Config{
				Keys:   channel.Keys{total.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.Minute)).To(BeTrue())
			Expect(DataOf(iter.Value().Get(total.Key()))).To(Equal(want))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should not count an input as stopped while a frame of it waits for a "+
			"calculation that is busy", func(ctx SpecContext) {
			a, b := stored(ctx, telem.Int64T), stored(ctx, telem.Int64T)
			sum := calculate(ctx, "return %s + %s", a, b)
			failing := calculate(ctx, "return 1000 / %s + %s", a, sum)
			settle(ctx)
			// The service saves the status of a failed step before it takes the next
			// frame, so an observer of statuses keeps it busy.
			var (
				busy    = make(chan struct{})
				release = make(chan struct{})
				once    sync.Once
			)
			DeferCleanup(svcs.Status.Observe().OnChange(func(
				_ context.Context,
				changes gorp.TxReader[status.Key, *status.Status[any]],
			) {
				for change := range changes {
					if change.Value != nil &&
						change.Value.Message == "Failed to run calculation" {
						once.Do(func() {
							close(busy)
							<-release
						})
					}
				}
			}))
			out := openStream(sum)
			openRequest(ctx, live, sum, failing)
			// The samples of b lie half a step after those of a.
			send := func(second int, samples ...int64) {
				GinkgoHelper()
				first := telem.TimeStamp(second) * telem.SecondTS
				const step = 250 * telem.Millisecond
				store(ctx, b, first.Add(step/2), step, ints(100, 200, 300, 400))
				store(ctx, a, first, step, ints(samples...))
			}
			send(1, 1, 2, 3, 4)
			send(2, 5, 6, 7, 0)
			Eventually(busy).Should(BeClosed())
			send(3, 9, 10, 11, 12)
			time.Sleep((join.Stop + 100*telem.Millisecond).Duration())
			close(release)
			// The outputs of the first second depend on what is stored at the open.
			want := ints(405, 106, 207, 300, 409, 110, 211, 312).Data
			var got []byte
			for !bytes.HasSuffix(got, ints(312).Data) {
				got = append(got, receive(out, sum, 1)...)
			}
			Expect(got[max(0, len(got)-len(want)):]).To(Equal(want))
		})

		It("Should give the state of two valves at each change of one", func(
			ctx SpecContext,
		) {
			a, b := stored(ctx, telem.BooleanT), stored(ctx, telem.BooleanT)
			output := calculate(ctx, "return %s or %s", a, b)
			settle(ctx)
			storeAt(ctx, a, 1, false)
			storeAt(ctx, b, 1, false)
			out := openStream(output)
			openRequest(ctx, live, output)
			for _, change := range []struct {
				valve      channel.Channel
				second     int
				open, want bool
			}{
				{valve: a, second: 10, open: true, want: true},
				{valve: b, second: 20, open: true, want: true},
				{valve: a, second: 30, open: false, want: true},
				{valve: b, second: 40, open: false, want: false},
			} {
				storeAt(ctx, change.valve, change.second, change.open)
				Expect(receive(out, output, 1)).
					To(Equal(telem.NewSeriesV(change.want).Data))
			}
		})
	})

	Describe("Quiet inputs", func() {
		DescribeTable("Should hold a stored sample that it reads as a string", func(
			ctx SpecContext,
			sample telem.Series,
			length int64,
		) {
			number, text := stored(ctx, telem.Int64T), stored(ctx, sample.DataType)
			output := calculate(ctx, "return %s + i64(len(%s))", number, text)
			settle(ctx)
			store(ctx, text, telem.SecondTS, telem.Second, sample)
			out := openStream(output)
			openRequest(ctx, live, output)
			storeAt[int64](ctx, number, 2, 100)
			out.expect(output, ints(100+length))
		},
			Entry("text", telem.NewSeriesV("abc"), int64(3)),
			Entry(
				"JSON",
				MustSucceed(telem.NewJSONSeriesV(map[string]int{"a": 1})),
				int64(7),
			),
			Entry("a UUID", telem.NewSeriesV(uuid.New()), int64(36)),
		)

		// timed creates a stored primary and the calculation of its sum with held.
		timed := func(
			ctx context.Context,
			held channel.Channel,
		) (primary, output channel.Channel) {
			GinkgoHelper()
			primary = stored(ctx, telem.Float64T)
			output = calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s + %s", primary, held),
				Primary:    new(primary.Key()),
			})
			return primary, output
		}

		It("Should give outputs once the primary reaches the oldest loaded sample of "+
			"an input far ahead of it", func(ctx SpecContext) {
			dense := stored(ctx, telem.Float64T)
			slow, output := timed(ctx, dense)
			settle(ctx)
			// A load reads back at most 65,536 samples, which here start after 5 s.
			samples := make([]float64, 70_000)
			for i := range samples {
				samples[i] = float64(i)
			}
			store(
				ctx,
				dense,
				telem.SecondTS,
				telem.Millisecond,
				telem.NewSeries(samples),
			)
			out := openStream(output)
			openRequest(ctx, live, output)
			storeAt(ctx, slow, 2, 0.5)
			for _, second := range []int{51, 61} {
				storeAt(ctx, slow, second, 0.5)
				out.expect(output, telem.NewSeriesV(float64((second-1)*1000)+0.5))
			}
		})

		It("Should hold an offset that two writers set, for a stream opened later and "+
			"after a restart too", func(ctx SpecContext) {
			offset := stored(ctx, telem.Float64T)
			fast, output := timed(ctx, offset)
			settle(ctx)
			// expectEach writes a sample of fast at each of seconds, and expects one
			// output for each that adds held.
			expectEach := func(svc *calculation.Service, held float64, seconds ...int) {
				GinkgoHelper()
				out := openStream(output)
				rm := openRequest(ctx, svc, output)
				for _, second := range seconds {
					storeAt(ctx, fast, second, float64(second))
					out.expect(output, telem.NewSeriesV(float64(second)+held))
				}
				rm.Close()
				out.stop()
			}
			storeAt(ctx, offset, 1, 0.25)
			expectEach(live, 0.25, 2, 3)
			storeAt(ctx, offset, 11, 0.5)
			expectEach(live, 0.5, 12, 13, 14, 40, 41, 42, 1000)
			// A day later, on a stream that opens then.
			expectEach(live, 0.5, 86_400, 86_401)
			expectEach(openService(), 0.5, 172_800)
			Expect(storedStatus(ctx, output)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should store a warning while an input has no value, and a success at the "+
			"first output", func(ctx SpecContext) {
			offset := stored(ctx, telem.Float64T)
			fast, output := timed(ctx, offset)
			settle(ctx)
			openRequest(ctx, live, output)
			for second := range 4 {
				storeAt(ctx, fast, second+1, float64(second+1))
			}
			expectStatus(ctx, output, SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Input has no value"),
				HaveField("Description", fmt.Sprintf(
					"%s has no value yet, so %s has no output.",
					offset.Name,
					output.Name,
				)),
			))
			storeAt(ctx, offset, 5, 0.5)
			storeAt(ctx, fast, 6, 6.0)
			expectStatus(ctx, output, SatisfyAll(
				HaveField("Variant", status.VariantSuccess),
				HaveField("Message", "Calculation running"),
				HaveField("Description", BeEmpty()),
			))
		})

		It("Should use the value of a chain from before the stream opened", func(
			ctx SpecContext,
		) {
			offset := stored(ctx, telem.Float64T)
			doubled := calculate(ctx, "return %s * 2.0", offset)
			fast, output := timed(ctx, calculate(ctx, "return %s * 2.0", doubled))
			store(
				ctx,
				offset,
				telem.SecondTS,
				telem.Second,
				telem.NewSeriesV(0.25, 0.5),
			)
			settle(ctx)
			out := openStream(output)
			openRequest(ctx, live, output)
			storeAt(ctx, fast, 5, 5.0)
			out.expect(output, telem.NewSeriesV(7.0))
		})

		It("Should wait for the next value of a maximum with no window", func(
			ctx SpecContext,
		) {
			offset := stored(ctx, telem.Float64T)
			fast, output := timed(ctx, calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s", offset),
				Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{}}},
			}))
			storeAt(ctx, offset, 1, 100.0)
			settle(ctx)
			out := openStream(output)
			openRequest(ctx, live, output)
			storeAt(ctx, fast, 5, 5.0)
			storeAt(ctx, offset, 6, 0.5)
			storeAt(ctx, fast, 7, 7.0)
			out.expect(output, telem.NewSeriesV(7.5))
		})

		It("Should warn that a calculation of a channel with no stored samples has no "+
			"value", func(ctx SpecContext) {
			offset := stored(ctx, telem.Float64T)
			fast, output := timed(ctx, calculateWith(ctx, calctestutil.Calculation{
				Expression: expr(
					"return %s + %s", offset, virtual(ctx, telem.Float64T),
				),
				Primary: new(offset.Key()),
			}))
			storeAt(ctx, offset, 1, 0.25)
			settle(ctx)
			openRequest(ctx, live, output)
			for second := range 5 {
				storeAt(ctx, fast, second+5, float64(second))
			}
			Eventually(storedStatus).WithArguments(ctx, output).
				Should(HaveField("Message", "Input has no value"))
		})
	})
})
