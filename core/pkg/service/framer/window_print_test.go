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
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Print: an average with a window", func() {
	It("Should print the outputs live and in history", func(ctx SpecContext) {
		c := openUseCore(ctx)
		pressure := c.stored(ctx, "pressure", telem.Float64T)
		offset := c.stored(ctx, "offset", telem.Float64T)
		average := MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
			Name: "average", Expression: "return offset",
			Operations: []calculation.Operation{
				{
					Variant: calculation.AvgOperation{
						Window: calculation.Window{Duration: new(telem.Minute)},
					},
				},
			},
		}))
		sum := c.calculation(ctx, "use_out", "pressure + average")
		w := c.openWriter(ctx, "live", 0, slices.Concat(pressure, offset))
		s := c.stream(ctx, average, sum)
		var averages, sums []useOutput
		for at := 0.0; at <= 200; at++ {
			if math.Mod(at, 10) == 0 {
				Expect(w.Write(frame.NewMulti(offset, []telem.Series{
					telem.NewSeriesV(useStamp(at)), telem.NewSeriesV(1000 * at),
				}))).To(BeTrue())
			}
			Expect(w.Write(frame.NewMulti(pressure, []telem.Series{
				telem.NewSeriesV(useStamp(at + 0.5)), telem.NewSeriesV(at),
			}))).To(BeTrue())
			for len(sums) == 0 || sums[len(sums)-1].stamp < at+0.5 {
				fr := s.next("no output at %v s", at+0.5)
				averages = outputsOf(fr, average, averages)
				sums = outputsOf(fr, sum, sums)
			}
		}
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
		s.close()
		readAverages := c.history(ctx, average, 0, 200.5)
		readSums := c.history(ctx, sum, 0, 200.5)
		fmt.Printf("PRINT average live %d: %v\n", len(averages), averages)
		fmt.Printf("PRINT average history %d: %v\n", len(readAverages), readAverages)
		fmt.Printf("PRINT sum live %d, history %d\n", len(sums), len(readSums))
		at := func(outputs []useOutput, stamp float64) any {
			for _, o := range outputs {
				if o.stamp == stamp {
					return o.value
				}
			}
			return "none"
		}
		for _, stamp := range []float64{60.5, 70, 70.5, 90, 90.5, 110.5, 120.5, 130.5} {
			fmt.Printf("PRINT sum at %v s: live %v, history %v\n",
				stamp, at(sums, stamp), at(readSums, stamp))
		}
	})
})
