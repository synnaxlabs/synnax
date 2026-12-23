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
	"math/rand/v2"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
)

// slowCell is one cell of the table: two inputs whose samples are 1 s apart.
type slowCell struct {
	// size is the number of samples of a block, offset how many seconds b is behind a,
	// and every the time between two blocks.
	size   int
	offset float64
	every  time.Duration
	// order is "a", "b", or "random", for the input that arrives first, "own" for two
	// writers that each send at the time of the sample, and "same" for two that send at
	// one moment.
	order string
}

var _ = Describe("Measure: two slow inputs, live against history", func() {
	DescribeTable("MEASURE", func(ctx SpecContext, m slowCell) {
		var (
			c    = openUseCore(ctx)
			keys = [2]channel.Keys{
				c.stored(ctx, "a", telem.Float64T),
				c.stored(ctx, "b", telem.Float64T),
			}
			sum     = c.calculation(ctx, "sum", "a + b")
			writers = [2]*framer.Writer{
				c.openWriter(ctx, "a", 1, keys[0]), c.openWriter(ctx, "b", 1, keys[1]),
			}
			live = c.stream(ctx, sum)
			raw  = c.stream(
				ctx,
				c.named(ctx, channel.MatchKeys(keys[0][1])),
				c.named(ctx, channel.MatchKeys(keys[1][1])),
			)
			blocks = int(60 * time.Second / m.every)
			send   = func(i, b int) {
				defer GinkgoRecover()
				stamps, values := make(
					[]telem.TimeStamp,
					m.size,
				), make(
					[]float64,
					m.size,
				)
				for j := range m.size {
					n := float64(b*m.size + j + 1)
					stamps[j], values[j] = useStamp(n+float64(i)*m.offset), n
					if i == 0 {
						values[j] *= 1000
					}
				}
				Expect(writers[i].Write(frame.NewMulti(keys[i], []telem.Series{
					telem.NewSeries(stamps), telem.NewSeries(values),
				}))).To(BeTrue())
			}
			outputs    []useOutput
			rightAtEnd int
			flips      int
			first      = map[int]int{}
			began      = time.Now()
		)
		defer live.close()
		defer raw.close()
		// seen counts the blocks of an input that reached a stream, and notes which
		// input
		// was the first to bring each block.
		seen := [2]int{}
		note := func(res framer.StreamerResponse) {
			for i := range 2 {
				for _, s := range res.Frame.Get(keys[i][1]).Series {
					for _, v := range s.Unmarshal[float64]() {
						n := int(v)
						if i == 0 {
							n /= 1000
						}
						if (n-1)%m.size != 0 {
							continue
						}
						seen[i]++
						if _, ok := first[n]; !ok {
							first[n] = i
							flips += i
						}
					}
				}
			}
		}
		for b := range blocks {
			var wg sync.WaitGroup
			at := began.Add(time.Duration(b) * m.every)
			switch m.order {
			case "own", "same":
				for i := range 2 {
					wg.Go(func() {
						when := at
						if m.order == "own" {
							when = at.Add(
								time.Duration(
									float64(i) * m.offset * float64(time.Second),
								),
							)
						}
						time.Sleep(time.Until(when))
						send(i, b)
					})
				}
			default:
				i := 0
				if m.order == "b" || m.order == "random" && rand.IntN(2) == 1 {
					i = 1
				}
				send(i, b)
				for seen[i] <= b {
					note(<-raw.responses)
				}
				// The calculation reads the frame from a stream of its own.
				time.Sleep(20 * time.Millisecond)
				send(1-i, b)
			}
			wg.Wait()
			end := time.After(time.Until(at.Add(m.every)))
			if b == blocks-1 {
				end = time.After(3 * time.Second)
			}
			for open := true; open; {
				select {
				case res := <-live.responses:
					outputs = outputsOf(res.Frame, sum, outputs)
				case res := <-raw.responses:
					note(res)
				case <-end:
					open = false
				}
			}
			n := float64((b + 1) * m.size)
			if len(outputs) > 0 && outputs[len(outputs)-1].value == 1001*n {
				rightAtEnd++
			}
		}
		for _, w := range writers {
			Expect(w.Close()).To(Succeed())
		}
		stored := c.history(ctx, sum, 0, float64(blocks*m.size)+m.offset)
		var (
			came, had               = map[float64]bool{}, map[float64]bool{}
			never, wrong, firstOnes int
		)
		for _, o := range outputs {
			came[o.value] = true
		}
		for _, o := range stored {
			had[o.value] = true
			if !came[o.value] {
				never++
				if o.stamp <= float64(m.size)+m.offset {
					firstOnes++
				}
			}
		}
		for _, o := range outputs {
			if !had[o.value] {
				wrong++
			}
		}
		last := "WRONG"
		if len(stored) > 0 && len(outputs) > 0 &&
			stored[len(stored)-1].value == outputs[len(outputs)-1].value {
			last = "right"
		}
		if len(stored) == 0 || len(outputs) == 0 {
			fmt.Printf(
				"\nMEASURE %+v EMPTY live %d history %d\n",
				m,
				len(outputs),
				len(stored),
			)
			return
		}
		fmt.Printf(
			"\nMEASURE size=%d offset=%.2f every=%s first=%s | live %d history %d | "+
				"history values never live %d (first block %d) | live values not in "+
				"history %d | newest value right after %d of %d blocks | last %s | "+
				"b arrived first %d of %d | live %v | history %v\n",
			m.size,
			m.offset,
			m.every,
			m.order,
			len(outputs),
			len(stored),
			never,
			firstOnes,
			wrong,
			rightAtEnd,
			blocks,
			last,
			flips,
			blocks,
			outputs[min(len(outputs), 6*m.size):min(len(outputs), 6*m.size+8)],
			stored[min(len(stored), 6*m.size):min(len(stored), 6*m.size+8)],
		)
	},
		Entry("1a", slowCell{3, 0, time.Second, "a"}),
		Entry("1b", slowCell{3, 0, time.Second, "b"}),
		Entry("1r", slowCell{3, 0, time.Second, "random"}),
		Entry("2a", slowCell{1, 0, time.Second, "a"}),
		Entry("2b", slowCell{1, 0, time.Second, "b"}),
		Entry("2r", slowCell{1, 0, time.Second, "random"}),
		Entry("3a", slowCell{1, 0.02, time.Second, "a"}),
		Entry("3b", slowCell{1, 0.02, time.Second, "b"}),
		Entry("3r", slowCell{1, 0.02, time.Second, "random"}),
		Entry("4a", slowCell{1, 0.02, 200 * time.Millisecond, "a"}),
		Entry("4b", slowCell{1, 0.02, 200 * time.Millisecond, "b"}),
		Entry("4r", slowCell{1, 0.02, 200 * time.Millisecond, "random"}),
		Entry("5 own time", slowCell{1, 0.02, time.Second, "own"}),
		Entry("5 one moment", slowCell{1, 0.02, time.Second, "same"}),
	)
})
