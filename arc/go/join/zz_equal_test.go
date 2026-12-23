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
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
)

func randomInput(
	r *rand.Rand,
	clock uint32,
	i int,
	span telem.TimeStamp,
) (in leadInput) {
	steps := []telem.TimeStamp{
		telem.TimeStamp(telem.Millisecond),
		2 * telem.TimeStamp(telem.Millisecond),
		5 * telem.TimeStamp(
			telem.Millisecond,
		),
		100 * telem.TimeStamp(telem.Millisecond),
		telem.TimeStamp(telem.Second),
	}
	var (
		step   = steps[r.IntN(len(steps))]
		at     = 10*telem.TimeStamp(telem.Second) + step*telem.TimeStamp(r.IntN(3))/2
		end    = at + span
		number = telem.NewAlignment(uint32(i*100+1), uint32(r.IntN(50)))
		by     = telem.Alignment(1)
		repeat = r.IntN(3) == 0
		gaps   = r.IntN(2) == 0
		jitter = r.IntN(3) == 0
	)
	if r.IntN(4) == 0 {
		by = telem.Alignment(2 + r.IntN(3))
	}
	if r.IntN(5) == 0 {
		number = telem.NewAlignment(uint32(i*100+1), ^uint32(0)-uint32(r.IntN(3000)))
	}
	if r.IntN(3) == 0 {
		at += span * telem.TimeStamp(r.IntN(100)) / 150
	}
	if r.IntN(3) == 0 {
		end -= span * telem.TimeStamp(r.IntN(100)) / 150
	}
	for len(in.stamps) < 3000 && at < end {
		in.stamps = append(in.stamps, at)
		in.clocks = append(in.clocks, clock)
		in.numbers = append(in.numbers, number)
		if uint64(number.SampleIndex())+uint64(by) > uint64(^uint32(0)) ||
			r.IntN(400) == 0 {
			number = telem.NewAlignment(number.DomainIndex()+1, uint32(r.IntN(9)))
		} else if r.IntN(300) == 0 {
			number += by * telem.Alignment(1+r.IntN(5))
		} else {
			number += by
		}
		if repeat && r.IntN(40) == 0 {
			continue
		}
		at += step
		if jitter {
			at += telem.TimeStamp(r.Int64N(int64(step)/2) - int64(step)/4)
		}
		if gaps && r.IntN(200) == 0 {
			at += telem.TimeStamp(telem.Millisecond) *
				telem.TimeStamp([]int{40, 700, 1600, 5000}[r.IntN(4)])
		}
	}
	return in
}

func print(out join.Output) string {
	h := sha256.New()
	for _, run := range out.Runs {
		fmt.Fprintf(
			h,
			"run %v %v %x",
			run.Time.Alignment,
			run.Time.TimeRange,
			run.Time.Data,
		)
		for _, v := range run.Values {
			fmt.Fprintf(h, "value %v %v %x", v.DataType, v.Alignment, v.Data)
		}
		for number := range run.Numbers.All() {
			fmt.Fprintf(h, " %d", number)
		}
		fmt.Fprintf(h, "domains %v", run.Domains)
	}
	fmt.Fprintf(h, "missing %v", out.Missing)
	return fmt.Sprintf("%x", h.Sum(nil)[:8])
}

var _ = Describe("EQUAL", func() {
	It("prints each random read", func() {
		f, err := os.Create(os.Getenv("EQUAL_OUT"))
		Expect(err).ToNot(HaveOccurred())
		defer func() { Expect(f.Close()).To(Succeed()) }()
		outputs := 0
		tries, err := strconv.Atoi(os.Getenv("EQUAL_TRIES"))
		Expect(err).ToNot(HaveOccurred())
		for try := range tries {
			r := rand.New(rand.NewPCG(uint64(try), 13125))
			span := telem.TimeStamp(telem.Second) *
				telem.TimeStamp([]int{2, 6, 30}[r.IntN(3)])
			inputs := make([]leadInput, 2+r.IntN(3))
			for i := range inputs {
				clock := uint32(i + 1)
				if i > 0 && r.IntN(4) == 0 {
					clock = 1
				}
				inputs[i] = randomInput(r, clock, i, span)
				if i > 0 && r.IntN(6) == 0 {
					inputs[i] = inputs[0]
				}
			}
			from, to := telem.TimeStamp(0), telem.TimeStamp(0)
			if r.IntN(3) == 0 {
				from = 10*telem.TimeStamp(
					telem.Second,
				) + span/telem.TimeStamp(
					2+r.IntN(5),
				)
				to = from + span/telem.TimeStamp(1+r.IntN(5))
			}
			if len(slices.Concat(inputs[0].stamps, inputs[1].stamps)) == 0 {
				continue
			}
			for _, size := range []int{1, 2, 3, 7, 16, 17, 100, 1000, 100_000} {
				for _, whole := range []bool{false, true} {
					if !whole && os.Getenv("EQUAL_WHOLE") != "" {
						continue
					}
					out := readRuns(inputs, from, to, size, whole)
					for _, run := range out.Runs {
						outputs += int(run.Time.Len())
					}
					_, err := fmt.Fprintln(f, try, size, whole, print(out))
					Expect(err).ToNot(HaveOccurred())
				}
			}
		}
		fmt.Printf("\nEQUAL outputs %d\n", outputs)
	})
})
