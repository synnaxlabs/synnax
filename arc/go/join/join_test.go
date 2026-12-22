// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// stamps returns a timestamp series of seconds, with the alignment of its first sample.
func stamps(alignment telem.Alignment, seconds ...float64) telem.Series {
	ts := make([]telem.TimeStamp, len(seconds))
	for i, s := range seconds {
		ts[i] = telem.TimeStamp(s * float64(telem.Second))
	}
	series := telem.NewSeries(ts)
	series.Alignment = alignment
	return series
}

func values(vs ...float64) telem.Series { return telem.NewSeriesV(vs...) }

// every returns the seconds from from to to, step apart.
func every(from, to, step float64) []float64 {
	var out []float64
	for s := from; s <= to; s += step {
		out = append(out, s)
	}
	return out
}

// floats returns the samples of a float64 series.
func floats(s telem.Series) []float64 {
	out := make([]float64, s.Len())
	for i := range out {
		out[i] = math.Float64frombits(telem.ByteOrder.Uint64(s.Data[i*8:]))
	}
	return out
}

// times returns the samples of a timestamp series.
func times(s telem.Series) []telem.TimeStamp {
	out := make([]telem.TimeStamp, s.Len())
	for i := range out {
		out[i] = telem.TimeStamp(telem.ByteOrder.Uint64(s.Data[i*8:]))
	}
	return out
}

// sample is one joined sample: its stamp in seconds, its alignment, and the value of
// each input.
type sample struct {
	seconds   float64
	alignment telem.Alignment
	values    []float64
}

// samples returns each joined sample of out, and the index of its run.
func samples(out join.Output) ([]sample, []int) {
	var (
		all  []sample
		runs []int
	)
	for r, run := range out.Runs {
		ts := times(run.Time)
		for k, t := range ts {
			vs := make([]float64, len(run.Values))
			for i, v := range run.Values {
				vs[i] = floats(v)[k]
			}
			all = append(all, sample{
				seconds:   float64(t) / float64(telem.Second),
				alignment: run.Time.Alignment + telem.Alignment(k),
				values:    vs,
			})
			runs = append(runs, r)
		}
	}
	return all, runs
}

// floatInputs returns n float64 inputs.
func floatInputs(n int) []join.Input {
	inputs := make([]join.Input, n)
	for i := range inputs {
		inputs[i] = join.Input{DataType: telem.Float64T}
	}
	return inputs
}

func newJoin(inputs, primary int, from telem.TimeStamp) *join.Join {
	GinkgoHelper()
	return MustSucceed(
		join.New(
			join.Config{Inputs: floatInputs(inputs), Primary: primary, From: from},
		),
	)
}

// readPaced reads the samples of each input in chunks of at most size, as Next's doc
// asks, and returns the output. The samples of an input are its stamps in seconds, and
// input 0 is the primary.
func readPaced(j *join.Join, size int, inputs ...[]float64) join.Output {
	GinkgoHelper()
	var (
		next   = make([]int, len(inputs))
		newest = make([]float64, len(inputs))
		out    join.Output
	)
	for i := range newest {
		newest[i] = math.Inf(-1)
	}
	last := inputs[0][len(inputs[0])-1]
	for {
		pick := -1
		for i, in := range inputs {
			done := next[i] == len(in) || (i != 0 && next[0] == len(inputs[0]) &&
				newest[i] >= last)
			if !done && (pick < 0 || newest[i] < newest[pick]) {
				pick = i
			}
		}
		if pick < 0 {
			break
		}
		end := min(next[pick]+size, len(inputs[pick]))
		chunk := inputs[pick][next[pick]:end]
		Expect(j.Push(
			pick,
			values(chunk...),
			stamps(telem.Alignment(next[pick]), chunk...),
		)).To(Succeed())
		next[pick], newest[pick] = end, chunk[len(chunk)-1]
		if earliest := slices.Min(newest); !math.IsInf(earliest, -1) {
			j.Next(telem.TimeStamp(earliest*float64(telem.Second)), &out)
		}
	}
	j.Next(telem.TimeStampMax, &out)
	return out
}

var _ = Describe("Join", func() {
	Describe("New", func() {
		It("Should refuse a join with no inputs", func() {
			Expect(join.New(join.Config{})).Error().
				To(MatchError(ContainSubstring("join needs at least one input")))
		})
		It("Should refuse a primary that is not an input", func() {
			Expect(join.New(join.Config{Inputs: floatInputs(1), Primary: 1})).Error().
				To(MatchError(validate.ErrValidation))
		})
		DescribeTable("Should refuse Whole for a join that gives no history of its own",
			func(primary int, live bool) {
				Expect(join.New(join.Config{
					Inputs:  floatInputs(2),
					Primary: primary,
					Live:    live,
					Whole:   true,
				})).Error().To(MatchError(validate.ErrValidation))
			},
			Entry("a named primary", 0, false),
			Entry("a live join", join.Automatic, true),
		)
		It("Should tell once what the alignments of each domain count", func() {
			j := MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(2),
				Primary: join.Automatic,
				Whole:   true,
			}))
			push := func(first float64) {
				for i, clock := range []uint32{7, 5} {
					at := stamps(
						telem.NewAlignment(uint32(i+3), uint32(first)),
						first,
						first+1,
					)
					at.Clock = clock
					Expect(j.Push(i, values(first, first+1), at)).To(Succeed())
				}
			}
			var out join.Output
			push(1)
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(HaveLen(1))
			Expect(out.Runs[0].Domains).To(Equal([]join.Domain{{
				Index: out.Runs[0].Numbers[0].First.DomainIndex(),
				Sources: []join.Source{
					{Clock: 5, Domain: 4},
					{Clock: 7, Domain: 3},
				},
			}}))
			out.Reset()
			push(3)
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(HaveLen(1))
			Expect(out.Runs[0].Numbers.Len()).To(Equal(2))
			Expect(out.Runs[0].Domains).To(BeEmpty())
		})
		It("Should refuse an input with no known density", func() {
			Expect(join.New(join.Config{Inputs: []join.Input{
				{DataType: telem.Float64T},
				{},
			}})).Error().To(MatchError(ContainSubstring(
				`input 1 has data type "", which has no known density`,
			)))
		})
		DescribeTable(
			"Should refuse arrival-timed inputs that the join cannot take",
			func(arrivalTimed int, live bool, message string) {
				inputs := floatInputs(2)
				inputs[arrivalTimed].ArrivalTimed = true
				Expect(join.New(join.Config{
					Inputs: inputs,
					Live:   live,
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"an arrival-timed primary",
				0,
				true,
				"primary input 0 cannot pair by arrival",
			),
			Entry("a history join", 1, false, "only a live join pairs by arrival"),
		)
	})

	Describe("Push", func() {
		It("Should refuse samples of another data type", func() {
			j := newJoin(1, 0, 0)
			Expect(j.Push(0, telem.NewSeriesV[int32](1), stamps(0, 1))).
				To(MatchError(ContainSubstring("input 0 has data type float64, not int32")))
		})
		It("Should refuse a different count of samples and stamps", func() {
			j := newJoin(1, 0, 0)
			Expect(j.Push(0, values(1, 2), stamps(0, 1))).
				To(MatchError(ContainSubstring("input 0 has 2 samples and 1 stamps")))
		})
		DescribeTable(
			"Should refuse a stamp that does not follow the last one pushed",
			func(first, second []float64) {
				j := newJoin(1, 0, 0)
				Expect(j.Push(0, values(first...), stamps(0, first...))).To(Succeed())
				Expect(j.Push(0, values(second...), stamps(1, second...))).
					To(MatchError(ContainSubstring("does not follow")))
			},
			Entry("in a later push", []float64{2}, []float64{2}),
			Entry("in the same push", []float64{1}, []float64{2, 2}),
		)
		It("Should skip live samples whose stamps do not follow the last one pushed",
			func() {
				j := MustSucceed(join.New(join.Config{
					Inputs: floatInputs(2),
					Live:   true,
				}))
				Expect(j.Push(1, values(1, 2, 3), stamps(0, 1, 2, 3))).To(Succeed())
				Expect(j.Push(1, values(20, 30, 40), stamps(0, 2, 3, 4))).To(Succeed())
				Expect(j.Push(0, values(7), stamps(0, 3))).To(Succeed())
				Expect(j.Push(0, values(8, 9), stamps(0, 3, 4))).To(Succeed())
				var out join.Output
				j.Next(telem.TimeStamp(4*telem.Second), &out)
				got, runs := samples(out)
				Expect(got).To(Equal([]sample{
					{3, 0, []float64{7, 3}},
					{4, 1, []float64{9, 40}},
				}))
				Expect(runs).To(Equal([]int{0, 0}))
			})
		It("Should skip a live sample that does not follow, and keep the samples on "+
			"each side of it in the push",
			func() {
				j := MustSucceed(join.New(join.Config{
					Inputs: floatInputs(2),
					Live:   true,
				}))
				Expect(j.Push(1, values(10, 30, 20), stamps(0, 1, 3, 2))).To(Succeed())
				Expect(j.Push(0, values(1, 2, 3, 4), stamps(0, 1, 2, 3, 4))).
					To(Succeed())
				var out join.Output
				j.Next(telem.TimeStamp(4*telem.Second), &out)
				got, _ := samples(out)
				Expect(got).To(Equal([]sample{
					{1, 0, []float64{1, 10}},
					{2, 1, []float64{2, 10}},
					{3, 2, []float64{3, 30}},
					{4, 3, []float64{4, 30}},
				}))
			})
	})

	Describe("Next", func() {
		It("Should pass the samples of one input with their alignments", func() {
			j := newJoin(1, 0, 0)
			Expect(j.Push(0, values(1, 2, 3), stamps(10, 1, 2, 3))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, runs := samples(out)
			Expect(got).To(Equal([]sample{
				{1, 10, []float64{1}},
				{2, 11, []float64{2}},
				{3, 12, []float64{3}},
			}))
			Expect(runs).To(Equal([]int{0, 0, 0}))
		})

		It("Should take the stamps of a primary that is not the first input", func() {
			j := newJoin(2, 1, 0)
			Expect(j.Push(0, values(10, 20), stamps(0, 1, 2))).To(Succeed())
			Expect(j.Push(1, values(1, 2, 3), stamps(7, 1, 1.5, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{1, 7, []float64{10, 1}},
				{1.5, 8, []float64{10, 2}},
				{2, 9, []float64{20, 3}},
			}))
		})

		It("Should pair inputs that share the primary's stamps", func() {
			j := newJoin(2, 0, 0)
			Expect(j.Push(0, values(1, 2), stamps(5, 1, 2))).To(Succeed())
			Expect(j.Push(1, values(10, 20), stamps(5, 1, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{1, 5, []float64{1, 10}},
				{2, 6, []float64{2, 20}},
			}))
		})

		It("Should hold the last value of an input at or before each stamp", func() {
			j := newJoin(2, 0, 0)
			Expect(
				j.Push(0, values(1, 2, 3, 4), stamps(0, 1, 1.5, 2, 2.5)),
			).To(Succeed())
			Expect(j.Push(1, values(10, 20), stamps(0, 1, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{1, 0, []float64{1, 10}},
				{1.5, 1, []float64{2, 10}},
				{2, 2, []float64{3, 20}},
				{2.5, 3, []float64{4, 20}},
			}))
		})

		It("Should give no output before an input has a sample", func() {
			j := newJoin(2, 0, 0)
			Expect(j.Push(0, values(1, 2), stamps(0, 1, 2))).To(Succeed())
			Expect(j.Push(1, values(20), stamps(0, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{{2, 1, []float64{2, 20}}}))
			Expect(out.Missing).To(Equal([]int{1}))
		})

		DescribeTable(
			"Should join only the stamps up to until, and the rest on a later call",
			func(until telem.TimeStamp) {
				j := newJoin(2, 0, 0)
				Expect(j.Push(0, values(1, 2, 3), stamps(0, 1, 2, 3))).To(Succeed())
				Expect(j.Push(1, values(10), stamps(0, 1))).To(Succeed())
				var out join.Output
				j.Next(until, &out)
				got, _ := samples(out)
				Expect(got).To(HaveLen(2))
				Expect(j.Push(1, values(30), stamps(1, 3))).To(Succeed())
				out.Reset()
				j.Next(telem.TimeStampMax, &out)
				got, _ = samples(out)
				Expect(got).To(Equal([]sample{{3, 2, []float64{3, 30}}}))
			},
			Entry("at a stamp", telem.TimeStamp(2*telem.Second)),
			Entry("1 ns before the next stamp", telem.TimeStamp(3*telem.Second-1)),
		)

		DescribeTable(
			"Should join a stretch in bulk as it joins each of its stamps alone",
			func(primary []float64, others [][]float64) {
				// A text input on the primary's clock keeps Next on its one-stamp path.
				// Its column leaves the output.
				read := func(alone bool) join.Output {
					GinkgoHelper()
					inputs := floatInputs(len(others) + 1)
					if alone {
						inputs = append(inputs, join.Input{DataType: telem.StringT})
					}
					j := MustSucceed(join.New(join.Config{Inputs: inputs}))
					Expect(j.Push(0, values(primary...), stamps(0, primary...))).
						To(Succeed())
					for i, o := range others {
						Expect(j.Push(i+1, values(o...), stamps(0, o...))).To(Succeed())
					}
					if alone {
						text := slices.Repeat([]string{"a"}, len(primary))
						Expect(j.Push(
							len(inputs)-1,
							texts(telem.StringT, text...),
							stamps(0, primary...),
						)).To(Succeed())
					}
					var out join.Output
					j.Next(telem.TimeStampMax, &out)
					for r := range out.Runs {
						out.Runs[r].Values = out.Runs[r].Values[:len(others)+1]
					}
					return out
				}
				bulk, alone := read(false), read(true)
				bulkSamples, bulkRuns := samples(bulk)
				aloneSamples, aloneRuns := samples(alone)
				Expect(bulkSamples).To(Equal(aloneSamples))
				Expect(bulkRuns).To(Equal(aloneRuns))
				Expect(bulk.Missing).To(Equal(alone.Missing))
			},
			Entry(
				"an input on the primary's clock that misses one stamp",
				every(1, 10, 1),
				[][]float64{append(every(1, 4, 1), every(6, 10, 1)...)},
			),
			Entry(
				"a held sample of an input that stopped before the stretch",
				every(1, 20, 1),
				[][]float64{every(1, 20, 1), every(0, 5, 1)},
			),
			Entry(
				"a stretch that ends at an input's sample between two stamps",
				every(1, 10, 1),
				[][]float64{every(1, 10, 1), every(0.5, 8.5, 2)},
			),
			Entry(
				"a held sample that gives way to the next at a stamp in the stretch",
				every(1, 12, 1),
				[][]float64{every(0, 9, 3)},
			),
			Entry(
				"an input with no sample before the first stamps",
				every(1, 10, 1),
				[][]float64{every(4, 10, 1)},
			),
			Entry(
				"an input on the primary's clock that stops after its rate changes",
				append(every(0, 30, 2), 31, 32, 33, 40, 41),
				[][]float64{append(every(0, 30, 2), 31, 32, 33)},
			),
			Entry(
				"an input on the primary's clock that misses a stamp late in a long "+
					"stretch",
				every(1, 200, 1),
				[][]float64{append(every(1, 149, 1), every(151, 200, 1)...)},
			),
			Entry(
				"an input that shares one stamp in ten, after one on the primary's clock",
				every(1, 200, 1),
				[][]float64{every(1, 200, 1), every(0, 200, 10)},
			),
		)

		It(
			"Should hold a sample from before From, with no output for the stamps before it",
			func() {
				j := newJoin(2, 0, telem.TimeStamp(10*telem.Second))
				Expect(j.Push(0, values(1, 2, 3), stamps(0, 8, 9, 10))).To(Succeed())
				Expect(j.Push(1, values(80, 90), stamps(0, 8, 9))).To(Succeed())
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				got, _ := samples(out)
				Expect(got).To(Equal([]sample{{10, 2, []float64{3, 90}}}))
				Expect(out.Missing).To(BeEmpty())
			},
		)

		It(
			"Should join live and historical reads to the same samples, past a gap too",
			func() {
				// other has no sample from 4 s to 9 s, so 7.5 s and 8 s hold its
				// sample at 4 s.
				primary := stamps(
					0,
					0,
					0.5,
					1,
					1.5,
					2,
					2.5,
					3,
					3.5,
					4,
					4.5,
					5,
					7.5,
					8,
					9,
					9.5,
				)
				primaryValues := values(
					1,
					2,
					3,
					4,
					5,
					6,
					7,
					8,
					9,
					10,
					11,
					12,
					13,
					14,
					15,
				)
				other := stamps(0, 0, 1, 2, 3, 4, 9)
				otherValues := values(10, 20, 30, 40, 50, 90)

				history := newJoin(2, 0, 0)
				Expect(history.Push(0, primaryValues, primary)).To(Succeed())
				Expect(history.Push(1, otherValues, other)).To(Succeed())
				var want join.Output
				history.Next(telem.TimeStampMax, &want)

				live := MustSucceed(join.New(join.Config{
					Inputs: floatInputs(2),
					Live:   true,
				}))
				var got join.Output
				// Each sample arrives at its stamp, and each primary sample is joined
				// at its arrival.
				for k := range primary.Len() {
					stamp := telem.TimeStamp(telem.ByteOrder.Uint64(primary.Data[k*8:]))
					for o := range other.Len() {
						if telem.TimeStamp(
							telem.ByteOrder.Uint64(other.Data[o*8:]),
						) == stamp {
							Expect(live.Push(
								1,
								telem.NewSeriesV(floats(otherValues)[o]),
								stamps(
									telem.Alignment(o),
									float64(stamp)/float64(telem.Second),
								),
							)).To(Succeed())
						}
					}
					Expect(live.Push(
						0,
						telem.NewSeriesV(floats(primaryValues)[k]),
						stamps(
							telem.Alignment(k),
							float64(stamp)/float64(telem.Second),
						),
					)).To(Succeed())
					live.Next(stamp, &got)
				}
				wantSamples, wantRuns := samples(want)
				gotSamples, gotRuns := samples(got)
				Expect(gotSamples).To(Equal(wantSamples))
				Expect(gotRuns).To(Equal(wantRuns))
				Expect(wantSamples).To(HaveLen(int(primary.Len())))
			},
		)
	})

	DescribeTable(
		"Should drop a live primary stamp before the samples that the cap passed",
		func(next float64, want sample) {
			j := MustSucceed(join.New(join.Config{
				Inputs: floatInputs(2),
				Live:   true,
			}))
			n := 1<<16 + 10
			vs, ss := make([]float64, n), make([]float64, n)
			for i := range ss {
				vs[i], ss[i] = float64(i), 1+float64(i)/1000
			}
			Expect(j.Push(1, values(vs...), stamps(0, ss...))).To(Succeed())
			var out join.Output
			j.Next(0, &out)
			Expect(j.Push(0, values(1, 2), stamps(0, 1.001, next))).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{want}))
			Expect(out.Missing).To(Equal([]int{1}))
		},
		Entry(
			"and join a stamp past the input's next sample",
			1.5,
			sample{1.5, 1, []float64{2, 500}},
		),
		Entry(
			"and join a stamp before the input's next sample",
			1.0095,
			sample{1.0095, 1, []float64{2, 9}},
		),
	)

	Describe("A history read whose primary ends first", func() {
		// A 1 Hz primary to 10 s and a 1 kHz input to 100 s, read in chunks of 4,096.
		primary := make([]float64, 11)
		for i := range primary {
			primary[i] = float64(i)
		}
		input := make([]float64, 100_001)
		for i := range input {
			input[i] = float64(i) / 1000
		}

		It("Should give each primary stamp an output", func() {
			got, _ := samples(readPaced(newJoin(2, 0, 0), 4096, primary, input))
			Expect(got).To(HaveLen(11))
			Expect(got[10]).To(Equal(sample{10, 10, []float64{10, 10}}))
		})
	})

	It(
		"Should hold every sample of an input that a history read has not passed",
		func() {
			j := newJoin(2, 0, 0)
			n := 1<<16 + 1
			vs, ss := make([]float64, n), make([]float64, n)
			for i := range ss {
				vs[i], ss[i] = float64(i), float64(i)/1000
			}
			Expect(j.Push(1, values(vs...), stamps(0, ss...))).To(Succeed())
			Expect(j.Push(0, values(1, 2), stamps(0, 0, 65.536))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{0, 0, []float64{1, 0}},
				{65.536, 1, []float64{2, 65536}},
			}))
		},
	)

	It("Should hold more than 65,536 unpassed primary samples in history",
		func() {
			j := newJoin(2, 0, 0)
			n := 1<<16 + 1
			vs, ss := make([]float64, n), make([]float64, n)
			for i := range ss {
				vs[i], ss[i] = float64(i), float64(i)/1000
			}
			Expect(j.Push(0, values(vs...), stamps(0, ss...))).To(Succeed())
		})

	Describe("Live", func() {
		newLive := func(from telem.TimeStamp) *join.Join {
			GinkgoHelper()
			return MustSucceed(join.New(join.Config{
				Inputs: floatInputs(2),
				From:   from,
				Live:   true,
			}))
		}
		seconds := func(s float64) telem.TimeStamp {
			return telem.TimeStamp(s * float64(telem.Second))
		}
		DescribeTable(
			"Should give each primary frame the newest value that has arrived of an "+
				"input whose stamps lag",
			func(lag float64) {
				j := newLive(0)
				var out join.Output
				const frames = 10
				for f := range frames {
					primary, input := make([]float64, 40), make([]float64, 20)
					for k := range primary {
						primary[k] = 10 + 0.001*float64(40*f+k)
					}
					for k := range input {
						input[k] = 10 - lag + 0.002*float64(20*f+k)
					}
					Expect(j.Push(
						0,
						values(primary...),
						stamps(telem.Alignment(40*f), primary...),
					)).To(Succeed())
					j.Next(seconds(primary[39]), &out)
					Expect(j.Push(1, values(input...), stamps(0, input...))).
						To(Succeed())
				}
				// The first frame comes before the input's first sample.
				got, _ := samples(out)
				Expect(got).To(HaveLen(40 * (frames - 1)))
				Expect(out.Missing).To(Equal([]int{1}))
			},
			Entry("200 ms of latency", 0.2),
			Entry("a clock 1 s behind", 1.0),
		)

		// storedValues and storedStamps hold samples at 1 Hz from 0 s to 16 s.
		storedValues, storedStamps := func() (telem.Series, telem.Series) {
			ss := make([]float64, 17)
			for i := range ss {
				ss[i] = float64(i)
			}
			return values(ss...), stamps(0, ss...)
		}()

		Describe("Load", func() {
			It(
				"Should hold the samples that a history join loads as pushed ones",
				func() {
					primary := []float64{18, 18.5, 19, 19.5, 20}
					pushed := newJoin(2, 0, seconds(18))
					Expect(pushed.Push(1, storedValues, storedStamps)).To(Succeed())
					Expect(pushed.Push(0, values(primary...), stamps(0, primary...))).
						To(Succeed())
					var want join.Output
					pushed.Next(telem.TimeStampMax, &want)
					loaded := newJoin(2, 0, seconds(18))
					Expect(loaded.Load(1, storedValues, storedStamps)).To(Succeed())
					Expect(loaded.Push(0, values(primary...), stamps(0, primary...))).
						To(Succeed())
					var got join.Output
					loaded.Next(telem.TimeStampMax, &got)
					wantSamples, _ := samples(want)
					gotSamples, _ := samples(got)
					Expect(gotSamples).To(HaveLen(5))
					Expect(gotSamples).To(Equal(wantSamples))
				},
			)
			It("Should refuse a load of an arrival-timed input", func() {
				inputs := floatInputs(2)
				inputs[1].ArrivalTimed = true
				j := MustSucceed(join.New(join.Config{
					Inputs: inputs,
					Live:   true,
				}))
				Expect(
					j.Load(1, storedValues, storedStamps),
				).To(MatchError(ContainSubstring(
					"input 1 is arrival-timed, so it loads no samples",
				)))
			})
			It("Should refuse a load of a history join after the input's first push",
				func() {
					j := newJoin(2, 0, 0)
					Expect(j.Push(1, values(1), stamps(0, 1))).To(Succeed())
					Expect(
						j.Load(1, values(2), stamps(1, 2)),
					).To(MatchError(ContainSubstring(
						"input 1 loads after its first push",
					)))
				},
			)
			It("Should refuse a loaded stamp of a history join that does not follow "+
				"the last", func() {
				j := newJoin(2, 0, 0)
				Expect(j.Load(1, values(1), stamps(0, 2))).To(Succeed())
				Expect(j.Load(1, values(2), stamps(0, 2))).
					To(MatchError(ContainSubstring("does not follow")))
			})
			It("Should give no output for the loaded samples of the primary", func() {
				j := newLive(0)
				Expect(j.Load(0, storedValues, storedStamps)).To(Succeed())
				Expect(j.Load(1, storedValues, storedStamps)).To(Succeed())
				Expect(j.Push(0, values(17), stamps(17, 17))).To(Succeed())
				Expect(j.Push(1, values(170), stamps(0, 17))).To(Succeed())
				var out join.Output
				j.Next(seconds(17), &out)
				got, _ := samples(out)
				Expect(got).To(Equal([]sample{{17, 17, []float64{17, 170}}}))
				Expect(out.Missing).To(BeEmpty())
			})
			It("Should skip the pushed samples that the loaded ones already hold",
				func() {
					j := newLive(0)
					Expect(j.Load(1, storedValues, storedStamps)).To(Succeed())
					Expect(j.Push(1, values(150, 160, 170), stamps(0, 15, 16, 17))).
						To(Succeed())
					Expect(j.Push(0, values(1, 2), stamps(0, 16, 17))).To(Succeed())
					var out join.Output
					j.Next(seconds(17), &out)
					got, _ := samples(out)
					Expect(got).To(Equal([]sample{
						{16, 0, []float64{1, 16}},
						{17, 1, []float64{2, 170}},
					}))
				})
		})

		// primaryAt pushes a primary frame of one sample at stamp seconds, joins it,
		// and returns how many samples it adds to out.
		primaryAt := func(j *join.Join, stamp float64, out *join.Output) int {
			GinkgoHelper()
			Expect(j.Push(0, values(stamp), stamps(telem.Alignment(stamp), stamp))).
				To(Succeed())
			before, _ := samples(*out)
			j.Next(seconds(stamp), out)
			after, _ := samples(*out)
			return len(after) - len(before)
		}

		It(
			"Should pair live stamps with the samples at or before them, not the newest",
			func() {
				j := newLive(0)
				Expect(j.Push(1, storedValues, storedStamps)).To(Succeed())
				var out join.Output
				for _, stamp := range []float64{1, 2, 3, 4, 5} {
					Expect(
						j.Push(0, values(stamp), stamps(telem.Alignment(stamp), stamp)),
					).
						To(Succeed())
					j.Next(seconds(stamp), &out)
				}
				got, _ := samples(out)
				Expect(got).To(HaveLen(5))
				Expect(out.Missing).To(BeEmpty())
			},
		)

		Describe("Arrival", func() {
			newArrival := func() *join.Join {
				GinkgoHelper()
				inputs := floatInputs(2)
				inputs[1].ArrivalTimed = true
				return MustSucceed(join.New(join.Config{
					Inputs: inputs,
					Live:   true,
				}))
			}

			It(
				"Should pair each primary stamp with the newest pushed sample, "+
					"whatever its stamps",
				func() {
					j := newArrival()
					Expect(j.Push(1, values(5, 6), stamps(0, 100, 101))).To(Succeed())
					Expect(j.Push(0, values(1, 2), stamps(0, 10, 11))).To(Succeed())
					var out join.Output
					j.Next(seconds(11), &out)
					Expect(j.Push(1, values(7), telem.Series{})).To(Succeed())
					Expect(j.Push(0, values(3), stamps(2, 12))).To(Succeed())
					j.Next(seconds(12), &out)
					all, _ := samples(out)
					Expect(all).To(Equal([]sample{
						{seconds: 10, alignment: 0, values: []float64{1, 6}},
						{seconds: 11, alignment: 1, values: []float64{2, 6}},
						{seconds: 12, alignment: 2, values: []float64{3, 7}},
					}))
					Expect(out.Missing).To(BeEmpty())
				},
			)

			It("Should give no output before an arrival input has a sample", func() {
				var out join.Output
				Expect(primaryAt(newArrival(), 1, &out)).To(BeZero())
				Expect(out.Missing).To(Equal([]int{1}))
			})

			It("Should hold the newest pushed sample after its pushes stop", func() {
				j := newArrival()
				for _, v := range []float64{1, 2} {
					Expect(j.Push(1, values(v), telem.Series{})).To(Succeed())
				}
				var out join.Output
				for _, stamp := range []float64{3, 5, 86_400} {
					Expect(primaryAt(j, stamp, &out)).To(Equal(1))
				}
				got, _ := samples(out)
				Expect(got[2].values).To(Equal([]float64{86_400, 2}))
			})
		})
	})
})
