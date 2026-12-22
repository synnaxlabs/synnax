// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: the first outputs of a calculation", func() {
	const (
		tries   = 60
		samples = 12
	)

	It("Should give an output for each sample sent after the ready message", func(
		ctx SpecContext,
	) {
		c := openUseCore(ctx)
		var late []string
		for try := range tries {
			a := c.stored(ctx, fmt.Sprintf("a_%d", try), telem.Float64T)
			b := c.stored(ctx, fmt.Sprintf("b_%d", try), telem.Float64T)
			one := c.calculation(
				ctx, fmt.Sprintf("one_%d", try), fmt.Sprintf("a_%d * 2", try),
			)
			two := c.calculation(
				ctx, fmt.Sprintf("two_%d", try), fmt.Sprintf("a_%d + b_%d", try, try),
			)
			s := c.stream(ctx, one, two)
			wa := c.openWriter(ctx, "a", 0, a)
			wb := c.openWriter(ctx, "b", 0, b)
			began := time.Now()
			// Sample n of a is at 20n ms, and that of b at 20n + 7 ms.
			for n := range samples {
				for i, w := range []struct {
					offset int
					scale  float64
				}{{0, 1}, {7, 1000}} {
					ms := 20*n + w.offset
					time.Sleep(time.Until(
						began.Add(time.Duration(ms) * time.Millisecond),
					))
					writer, keys := wa, a
					if i == 1 {
						writer, keys = wb, b
					}
					Expect(writer.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(useStamp(float64(ms) / 1000)),
						telem.NewSeriesV(w.scale * float64(n+1)),
					}))).To(BeTrue())
				}
			}
			var ones, twos []useOutput
			last := float64(20*(samples-1)) / 1000
			end := time.After(3 * time.Second)
			for open := true; open; {
				select {
				case res := <-s.responses:
					ones = outputsOf(res.Frame, one, ones)
					twos = outputsOf(res.Frame, two, twos)
					open = len(ones) < samples || len(twos) == 0 ||
						twos[len(twos)-1].stamp < last
				case <-end:
					open = false
				}
			}
			Expect(wa.Close()).To(Succeed())
			Expect(wb.Close()).To(Succeed())
			s.close()
			// The first sample of a has no value of b. The join waits for a late sample
			// once it knows two gaps of a, so the samples at 20 and 40 ms can share an
			// output 1 ns after another one. Every later sample has its own. When the
			// first sample of b comes after a passed those three, none of them has a
			// value of b, so the first output is at 60 ms.
			found, early := set.New[float64](), false
			for _, o := range twos {
				found.Add(o.stamp)
				early = early || o.stamp < seconds(60) && int(o.value)%1000 == 3
			}
			var missing []float64
			if !early && len(twos) > 0 && twos[0].stamp < seconds(40) {
				missing = append(missing, seconds(40))
			}
			for n := 3; n < samples; n++ {
				if at := seconds(float64(20 * n)); !found.Contains(at) {
					missing = append(missing, at)
				}
			}
			if len(ones) < samples || len(missing) > 0 {
				late = append(late, fmt.Sprintf(
					"try %d: one input %d of %d outputs, two inputs miss %v, first %v",
					try, len(ones), samples, missing, twos[:min(4, len(twos))],
				))
			}
		}
		Expect(late).To(BeEmpty(), "%d of %d tries", len(late), tries)
	}, SpecTimeout(8*time.Minute))
	It("Should give an output for each sample sent after the first output", func(
		ctx SpecContext,
	) {
		c := openUseCore(ctx)
		var late []string
		for try := range tries {
			a := c.stored(ctx, fmt.Sprintf("held_a_%d", try), telem.Float64T)
			b := c.stored(ctx, fmt.Sprintf("held_b_%d", try), telem.Float64T)
			sum := c.calculation(
				ctx,
				fmt.Sprintf("held_%d", try),
				fmt.Sprintf("held_a_%d + held_b_%d", try, try),
			)
			s := c.stream(ctx, sum)
			wa := c.openWriter(ctx, "a", 0, a)
			wb := c.openWriter(ctx, "b", 0, b)
			// Sample n of a is at 20n ms and has the value n + 1. That of b is 7 ms
			// later and has a thousand times that value.
			writeA := func(n int) {
				GinkgoHelper()
				Expect(wa.Write(frame.NewMulti(a, []telem.Series{
					telem.NewSeriesV(useStamp(float64(20*n) / 1000)),
					telem.NewSeriesV(float64(n + 1)),
				}))).To(BeTrue())
			}
			writeB := func(n int) {
				GinkgoHelper()
				Expect(wb.Write(frame.NewMulti(b, []telem.Series{
					telem.NewSeriesV(useStamp(float64(20*n+7) / 1000)),
					telem.NewSeriesV(1000 * float64(n+1)),
				}))).To(BeTrue())
			}
			writeA(0)
			writeB(0)
			// Both inputs have a value once this output is there.
			outputs := outputsOf(s.next("try %d has no first output", try), sum, nil)
			began := time.Now()
			for n := 1; n < samples; n++ {
				time.Sleep(time.Until(
					began.Add(time.Duration(20*n) * time.Millisecond),
				))
				writeA(n)
				time.Sleep(7 * time.Millisecond)
				writeB(n)
			}
			// A late sample shares an output 1 ns after another one, so the value of a
			// tells which samples have an output.
			missing := func() (missing []int) {
				found := set.New[int]()
				for _, o := range outputs {
					found.Add(int(o.value) % 1000)
				}
				for n := 2; n < samples; n++ {
					if !found.Contains(n + 1) {
						missing = append(missing, 20*n)
					}
				}
				return missing
			}
			end := time.After(3 * time.Second)
			for open := true; open && len(missing()) > 0; {
				select {
				case res := <-s.responses:
					outputs = outputsOf(res.Frame, sum, outputs)
				case <-end:
					open = false
				}
			}
			Expect(wa.Close()).To(Succeed())
			Expect(wb.Close()).To(Succeed())
			s.close()
			if gaps := missing(); len(gaps) > 0 {
				late = append(late, fmt.Sprintf(
					"try %d: no output for a at %v ms, outputs %v", try, gaps, outputs,
				))
			}
		}
		Expect(late).To(BeEmpty(), "%d of %d tries", len(late), tries)
	}, SpecTimeout(8*time.Minute))
})
