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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// rawStamps returns a timestamp series of ts, with the alignment of its first sample.
func rawStamps(alignment telem.Alignment, ts ...telem.TimeStamp) telem.Series {
	s := telem.NewSeries(ts)
	s.Alignment = alignment
	return s
}

// flat is every joined sample of an output, with its run index.
type flat struct {
	stamps     []telem.TimeStamp
	alignments []telem.Alignment
	values     [][]byte
	runs       []int
}

func flatten(out join.Output) flat {
	var f flat
	for r, run := range out.Runs {
		for k, t := range times(run.Time) {
			f.stamps = append(f.stamps, t)
			f.alignments = append(f.alignments, run.Time.Alignment+telem.Alignment(k))
			var b []byte
			for _, v := range run.Values {
				d := int(v.DataType.Density())
				b = append(b, v.Data[k*d:(k+1)*d]...)
			}
			f.values = append(f.values, b)
			f.runs = append(f.runs, r)
		}
	}
	return f
}

const ms = telem.TimeStamp(telem.Millisecond)

// inputsOf returns an input of each data type of dts.
func inputsOf(dts []telem.DataType) []join.Input {
	inputs := make([]join.Input, len(dts))
	for i, dt := range dts {
		inputs[i] = join.Input{DataType: dt}
	}
	return inputs
}

func secs(s float64) telem.TimeStamp {
	return telem.TimeStamp(s * float64(telem.Second))
}

// next returns the input of ts to push from next when pos counts the pushed stamps of
// each: the last input with none, or else the one with the earliest newest stamp. It
// returns false when every stamp is pushed.
func next(ts [][]telem.TimeStamp, pos []int) (int, bool) {
	best, ok := 0, false
	for i := range ts {
		switch {
		case pos[i] == len(ts[i]):
		case pos[i] == 0, !ok, pos[best] > 0 && ts[i][pos[i]-1] < ts[best][pos[best]-1]:
			best, ok = i, true
		}
	}
	return best, ok
}

// pace reads ts in history the way a reader paces its inputs: it pushes a chunk of the
// input with the earliest newest stamp, then passes the earliest newest stamp of the
// inputs that have more. It returns the first failed push, or nil.
func pace(
	j *join.Join,
	ts [][]telem.TimeStamp,
	chunk int,
	out *join.Output,
) error {
	pos := make([]int, len(ts))
	for {
		best, ok := next(ts, pos)
		if !ok {
			break
		}
		hi := min(len(ts[best]), pos[best]+chunk)
		t := telem.NewSeries(ts[best][pos[best]:hi])
		t.Alignment = telem.Alignment(pos[best])
		if err := j.Push(
			best,
			telem.NewSeries(make([]float64, hi-pos[best])),
			t,
		); err != nil {
			return err
		}
		pos[best] = hi
		until, ready := telem.TimeStampMax, true
		for i := range ts {
			if pos[i] == 0 {
				ready = false
				break
			}
			if pos[i] < len(ts[i]) {
				until = min(until, ts[i][pos[i]-1])
			}
		}
		if ready {
			j.Next(until, out)
		}
	}
	j.Next(telem.TimeStampMax, out)
	return nil
}

var _ = Describe("Join", func() {
	Describe("Next", func() {
		DescribeTable(
			"Should start a new run when the alignments of the primary jump",
			func(before int) {
				j := newJoin(2, 0, 0)
				ss := every(1, float64(before+1), 1)
				want := make([]sample, len(ss))
				tens := make([]float64, len(ss))
				for i, s := range ss {
					want[i] = sample{s, telem.Alignment(i), []float64{s, 10 * s}}
					tens[i] = 10 * s
				}
				want[before].alignment = 1000
				Expect(j.Push(1, values(tens...), stamps(0, ss...))).To(Succeed())
				Expect(j.Push(0, values(ss[:before]...), stamps(0, ss[:before]...))).
					To(Succeed())
				Expect(j.Push(0, values(ss[before]), stamps(1000, ss[before]))).
					To(Succeed())
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				got, runs := samples(out)
				Expect(got).To(Equal(want))
				Expect(runs).To(Equal(append(make([]int, before), 1)))
			},
			Entry("after 2 stamps", 2),
			Entry("after 100 stamps", 100),
		)

		It("Should give the run at the last stamp a time range that ends after it "+
			"starts",
			func() {
				j := newJoin(1, 0, 0)
				Expect(j.Push(0, values(1), rawStamps(0, telem.TimeStampMax))).
					To(Succeed())
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				Expect(out.Runs).To(HaveLen(1))
				tr := out.Runs[0].Time.TimeRange
				Expect(tr.End).To(BeNumerically(">=", tr.Start))
			})

		It("Should join three inputs of mixed densities", func() {
			j := MustSucceed(join.New(join.Config{
				Inputs: inputsOf(
					[]telem.DataType{telem.Int8T, telem.Uint64T, telem.TimestampT},
				),
				Primary: 1,
			}))
			Expect(j.Push(0, telem.NewSeriesV[int8](-1, -2), stamps(0, 1, 3))).
				To(Succeed())
			Expect(j.Push(
				2,
				telem.NewSeriesV[telem.TimeStamp](7, 8),
				stamps(0, 0.5, 2.5),
			)).
				To(Succeed())
			Expect(j.Push(
				1,
				telem.NewSeriesV[uint64](1<<63, 1<<63+1, 1<<63+2),
				stamps(4, 1, 2, 3),
			)).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(HaveLen(1))
			run := out.Runs[0]
			Expect(run.Values[0].Data).
				To(Equal(telem.NewSeriesV[int8](-1, -1, -2).Data))
			Expect(run.Values[1].Data).
				To(Equal(telem.NewSeriesV[uint64](1<<63, 1<<63+1, 1<<63+2).Data))
			Expect(run.Values[2].Data).
				To(Equal(telem.NewSeriesV[telem.TimeStamp](7, 7, 8).Data))
			Expect(run.Time.Alignment).To(Equal(telem.Alignment(4)))
		})

		It("Should start a new run after a reset and continue it without one", func() {
			j := newJoin(1, 0, 0)
			var out join.Output
			Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			Expect(j.Push(0, values(2), stamps(1, 2))).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(HaveLen(1))
			out.Reset()
			Expect(j.Push(0, values(3), stamps(2, 3))).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(HaveLen(1))
			Expect(out.Runs[0].Time.Alignment).To(Equal(telem.Alignment(2)))
			Expect(times(out.Runs[0].Time)).To(HaveLen(1))
		})

		It("Should treat From edge stamps as the design says", func() {
			j := newJoin(2, 0, telem.TimeStamp(5*telem.Second))
			Expect(j.Push(1, values(1, 2, 3), stamps(0, 1, 2, 3))).To(Succeed())
			Expect(j.Push(0, values(1, 2, 3), stamps(0, 1, 5, 7))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, runs := samples(out)
			Expect(got).To(Equal([]sample{
				{5, 1, []float64{2, 3}},
				{7, 2, []float64{3, 3}},
			}))
			Expect(runs).To(Equal([]int{0, 0}))
		})

		It("Should never reach the cap in a paced history read when the primary has a "+
			"gap beside a 1 kHz input", func() {
			var primary []telem.TimeStamp
			for s := range 11 {
				primary = append(primary, secs(float64(s)))
			}
			for s := 120; s <= 130; s++ {
				primary = append(primary, secs(float64(s)))
			}
			input := make([]telem.TimeStamp, 130_001)
			for k := range input {
				input[k] = telem.TimeStamp(k) * ms
			}
			j := newJoin(2, 0, 0)
			var out join.Output
			Expect(pace(j, [][]telem.TimeStamp{primary, input}, 4096, &out)).
				To(Succeed())
			got, _ := samples(out)
			Expect(got).To(HaveLen(len(primary)))
		})
	})
})

// TestJoinAllocs checks the steady push loop allocates nothing per sample after its
// warm-up, live and in history.
func TestJoinAllocs(t *testing.T) {
	for _, live := range []bool{false, true} {
		const frames, size = 400, 40
		j, err := join.New(join.Config{
			Inputs: []join.Input{{DataType: telem.Float64T}, {DataType: telem.Int16T}},
			Live:   live,
		})
		if err != nil {
			t.Fatal(err)
		}
		type frame struct{ p, pt, o, ot telem.Series }
		fs := make([]frame, frames)
		for f := range fs {
			pt, ot := make([]telem.TimeStamp, size), make([]telem.TimeStamp, size/2)
			for k := range pt {
				pt[k] = telem.TimeStamp(f*size+k) * ms
			}
			for k := range ot {
				ot[k] = telem.TimeStamp(f*size+2*k) * ms
			}
			fs[f] = frame{
				p:  telem.NewSeries(make([]float64, size)),
				pt: telem.NewSeries(pt),
				o:  telem.NewSeries(make([]int16, size/2)),
				ot: telem.NewSeries(ot),
			}
			fs[f].pt.Alignment = telem.Alignment(f * size)
		}
		var out join.Output
		f := 0
		step := func() {
			fr := fs[f]
			f++
			if err := j.Push(1, fr.o, fr.ot); err != nil {
				t.Fatal(err)
			}
			if err := j.Push(0, fr.p, fr.pt); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			j.Next(telem.TimeStamp(f*size-1)*ms, &out)
		}
		for range 50 {
			step()
		}
		if allocs := testing.AllocsPerRun(300, step); allocs != 0 {
			t.Errorf("live %v: %v allocations per frame", live, allocs)
		}
		if len(out.Missing) != 0 {
			t.Errorf("live %v: inputs %v missing", live, out.Missing)
		}
	}
}
