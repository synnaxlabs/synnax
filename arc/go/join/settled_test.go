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
)

var _ = Describe("Reading a lead beside other inputs", func() {
	// every returns n stamps, a step apart.
	every := func(n int, start, step telem.TimeStamp) []telem.TimeStamp {
		ts := make([]telem.TimeStamp, n)
		for k := range ts {
			ts[k] = start + telem.TimeStamp(k)*step
		}
		return ts
	}
	const start = telem.Alignment(7 << 32)
	lead := func() leadInput { return numbered(1, start, every(200, 0, 100*ms)) }
	other := func() leadInput {
		return numbered(2, telem.NewAlignment(9, 0), every(60, 30*ms, 350*ms))
	}

	// besideConstant returns the outputs of a history join of inputs and of an
	// arrival-timed input at place, whose samples it checks and leaves out.
	besideConstant := func(
		inputs []leadInput,
		place, size int,
		whole bool,
	) []leadOutput {
		GinkgoHelper()
		out := readRuns(inputs, -2000*telem.SecondTS, 0, size, whole, place)
		if whole {
			Expect(out.Runs).To(HaveLen(1))
		}
		outputs := leadOutputs(out)
		for k := range outputs {
			o := &outputs[k]
			Expect(o.Samples[place]).To(Equal(70), "output %d", k)
			o.Samples = slices.Delete(o.Samples, place, place+1)
		}
		return outputs
	}

	DescribeTable("Should give the outputs of the rule in reads of any size, and "+
		"beside an arrival-timed input",
		func(inputs func() []leadInput) {
			all := inputs()
			want := leadReference(all)
			Expect(len(want)).To(BeNumerically(">", 100))
			for _, size := range []int{1, 7, 100, 1 << 15} {
				expectOutputs(readLead(all, -2000*telem.SecondTS, 0, size), want)
				for place := range len(all) + 1 {
					expectOutputs(besideConstant(all, place, size, false), want)
					expectOutputs(besideConstant(all, place, size, true), want)
				}
			}
		},
		Entry("where one input is alone", func() []leadInput {
			return []leadInput{lead()}
		}),
		Entry("where two inputs have the same stamps", func() []leadInput {
			return []leadInput{lead(), lead()}
		}),
		Entry("where two inputs are on one clock at other stamps",
			func() []leadInput {
				return []leadInput{
					lead(),
					numbered(1, start+500, every(60, 30*ms, 350*ms)),
				}
			},
		),
		Entry("where the stamps are before 1970", func() []leadInput {
			return []leadInput{
				numbered(1, start, every(200, -1000*telem.SecondTS, 100*ms)),
				numbered(2, start, every(56, -1000*telem.SecondTS+30*ms, 350*ms)),
			}
		}),
		Entry("where a third input on the clock of the lead lacks samples",
			func() []leadInput {
				hole := lead()
				hole.stamps = slices.Delete(hole.stamps, 101, 104)
				hole.clocks = slices.Delete(hole.clocks, 101, 104)
				hole.numbers = slices.Delete(hole.numbers, 101, 104)
				return []leadInput{lead(), other(), hole}
			},
		),
		Entry("where a third input on the clock of the lead has more samples",
			func() []leadInput {
				third := numbered(1, start, every(400, 0, 50*ms))
				first := leadInput{}
				for k, t := range third.stamps {
					if k < 200 || k%2 == 0 {
						first.stamps = append(first.stamps, t)
						first.clocks = append(first.clocks, 1)
						first.numbers = append(first.numbers, third.numbers[k])
					}
				}
				return []leadInput{first, other(), third}
			},
		),
		Entry("where a third input on the clock of the lead has other numbers",
			func() []leadInput {
				third := lead()
				for k := 101; k < len(third.numbers); k++ {
					third.numbers[k] -= 50
				}
				return []leadInput{lead(), other(), third}
			},
		),
		Entry("where the number of a sample passes the last of its domain",
			func() []leadInput {
				// The number of the sample at start is this far into its domain.
				offset := numberOf(map[uint32]uint64{1: uint64(start)}).SampleIndex()
				first := lead()
				for k := range first.numbers {
					first.numbers[k] += telem.Alignment(math.MaxUint32 - offset - 100)
				}
				return []leadInput{first, other()}
			},
		),
	)

	It("Should give each output the text of a text input at its stamp", func() {
		j := MustSucceed(join.New(join.Config{
			Inputs: []join.Input{
				{DataType: telem.Float64T},
				{DataType: telem.StringT},
			},
			Primary: join.Automatic,
		}))
		lead().push(j, 0, 0, 200)
		words := []string{"off", "on", "", "a longer text"}
		t := telem.NewSeries(every(len(words), 250*ms, 5000*ms))
		t.Clock = 2
		Expect(j.Push(1, texts(telem.StringT, words...), t)).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		seconds, got := joinedTexts(out, 1)
		Expect(got).To(HaveLen(197))
		for k, second := range seconds {
			Expect(
				got[k],
			).To(Equal(words[min(3, int((second-0.25)/5))]), "output %d", k)
		}
	})
})
