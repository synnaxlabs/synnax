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
	"time"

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

// Pressure sends each second and offset each 10 s. The sum of pressure and an average
// of offset over 60 s has one output for each sample of pressure. No read may change
// the value at a stamp: not its page size, and not whether it is live or in history.
var _ = Describe("Check: an average with a window in another calculation", func() {
	const last = 300.0
	read := func(
		ctx SpecContext,
		c *useCore,
		ch channel.Channel,
		page int64,
	) map[float64]float64 {
		GinkgoHelper()
		it := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:      useRequest(ch),
			Bounds:    telem.TimeRange{Start: useStamp(0), End: useStamp(last) + 1},
			ChunkSize: page,
		}))
		values := make(map[float64]float64)
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; {
			for _, o := range outputsOf(it.Value(), ch, nil) {
				values[o.stamp] = o.value
			}
			ok = it.Next(framer.IteratorAutoSpan)
		}
		Expect(it.Error()).To(Succeed())
		Expect(it.Close()).To(Succeed())
		return values
	}
	// store returns the sum and its live outputs, after all samples are stored.
	store := func(ctx SpecContext, c *useCore) (channel.Channel, map[float64]float64) {
		GinkgoHelper()
		pressure := c.stored(ctx, "pressure", telem.Float64T)
		offset := c.stored(ctx, "offset", telem.Float64T)
		average := MustSucceed(c.creator.Create(ctx, calctestutil.Calculation{
			Name: "average", Expression: "return offset",
			Operations: []calculation.Operation{{
				Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(telem.Minute)},
				},
			}},
		}))
		sum := c.calculation(ctx, "use_out", "pressure + average")
		s := c.stream(ctx, sum, average)
		w := c.openWriter(ctx, "live", 0, append(pressure, offset...))
		write := func(keys channel.Keys, at, value float64) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(useStamp(at)), telem.NewSeriesV(value),
			}))).To(BeTrue())
		}
		live, averages := make(map[float64]float64), make(map[float64]float64)
		await := func(outputs map[float64]float64, at float64) {
			GinkgoHelper()
			for {
				if _, ok := outputs[at]; ok {
					return
				}
				fr := s.next("no output at %v s", at)
				for _, o := range outputsOf(fr, sum, nil) {
					live[o.stamp] = o.value
				}
				for _, o := range outputsOf(fr, average, nil) {
					averages[o.stamp] = o.value
				}
			}
		}
		for at := 0.0; at < last; at++ {
			if math.Mod(at, 10) == 0 {
				write(offset, at, 1000*at)
				await(averages, at)
			}
			write(pressure, at+0.5, at)
			await(live, at+0.5)
		}
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
		s.close()
		return sum, live
	}
	differences := func(got, want map[float64]float64) (lines []string) {
		for at := 0.5; at < last; at++ {
			g, w := "no output", "no output"
			if v, ok := got[at]; ok {
				g = fmt.Sprint(v)
			}
			if v, ok := want[at]; ok {
				w = fmt.Sprint(v)
			}
			if g != w {
				lines = append(lines, fmt.Sprintf("%s at %v s, want %s", g, at, w))
			}
		}
		if n := len(lines); n > 5 {
			lines = append(lines[:5], fmt.Sprintf(
				"%d stamps differ, %d outputs, want %d", n, len(got), len(want),
			))
		}
		return lines
	}
	It("Should give one value for each stamp in reads of each page size",
		SpecTimeout(time.Minute), func(ctx SpecContext) {
			c := openUseCore(ctx)
			sum, _ := store(ctx, c)
			whole := read(ctx, c, sum, 100_000)
			Expect(whole).ToNot(BeEmpty())
			for _, page := range []int64{3, 10, 50} {
				Expect(differences(read(ctx, c, sum, page), whole)).
					To(BeEmpty(), "a page of %d", page)
			}
		},
	)
	It("Should give the live value of each stamp in history",
		SpecTimeout(time.Minute), func(ctx SpecContext) {
			c := openUseCore(ctx)
			sum, live := store(ctx, c)
			Expect(differences(read(ctx, c, sum, 0), live)).To(BeEmpty())
		},
	)
})
