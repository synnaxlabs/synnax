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
			// output 1 ns after another one. Every later sample has its own.
			found, early := set.New[float64](), false
			for _, o := range twos {
				found.Add(o.stamp)
				early = early || o.stamp < seconds(60) && int(o.value)%1000 == 3
			}
			var missing []float64
			if !early {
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
})
