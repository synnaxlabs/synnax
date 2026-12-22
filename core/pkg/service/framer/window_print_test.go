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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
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
		for at := 0.0; at <= 300; at++ {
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
		read := func(ch channel.Channel, chunk int64, step telem.TimeSpan) []useOutput {
			GinkgoHelper()
			var outputs []useOutput
			iter := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys: useRequest(ch),
				Bounds: telem.TimeRange{
					Start: useStamp(0),
					End:   useStamp(300.5) + 1,
				},
				ChunkSize: chunk,
			}))
			for ok := iter.SeekFirst() && iter.Next(step); ok; ok = iter.Next(step) {
				outputs = outputsOf(iter.Value(), ch, outputs)
			}
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			return outputs
		}
		show := func(name string, outputs []useOutput) {
			var kept []useOutput
			for _, o := range outputs {
				if o.stamp >= 235 {
					kept = append(kept, o)
				}
			}
			fmt.Printf("PRINT %s: %d in all; from 235 s %v\n", name, len(outputs), kept)
		}
		show("average live", averages)
		show("average history, whole", read(average, 0, telem.TimeSpanMax))
		show("average history, auto", read(average, 0, framer.IteratorAutoSpan))
		show("average history, chunk 10", read(average, 10, framer.IteratorAutoSpan))
		show("average history, chunk 3", read(average, 3, framer.IteratorAutoSpan))
		show("sum live", sums)
		show("sum history, whole", read(sum, 0, telem.TimeSpanMax))
		show("sum history, auto", read(sum, 0, framer.IteratorAutoSpan))
		show("sum history, chunk 10", read(sum, 10, framer.IteratorAutoSpan))
	})
})
