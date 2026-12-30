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
	"cmp"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
)

// Each frame waits until a stream gave the one before it, so the order in which the
// calculation gets the samples is sure on a slow host too.
var _ = Describe("Check: a sample that a later output overtakes", func() {
	DescribeTable("Should give the outputs of the lead",
		func(ctx SpecContext, late bool) {
			var (
				c      = openUseCore(ctx)
				groups = []channel.Keys{
					c.stored(
						ctx,
						"a",
						telem.Float64T,
					),
					c.stored(ctx, "b", telem.Float64T),
				}
				tasks = []timedTask{
					{scale: 1, at: slices.Concat(
						everyMillis(20, 0, 75), everyMillis(20, 3500, 75),
					)},
					{scale: 1000, at: everyMillis(20, 7, 250)},
				}
				frames  []timedFrame
				inputs  = make([]timedInput, len(tasks))
				writers = make([]*framer.Writer, len(tasks))
			)
			for i, task := range tasks {
				inputs[i].clock = i
				for _, f := range task.frames(i) {
					frames = append(frames, f)
					inputs[i].stamps = append(inputs[i].stamps, f.stamps...)
					inputs[i].values = append(inputs[i].values, f.values...)
				}
				writers[i] = c.openWriter(ctx, []string{"a", "b"}[i], 0, groups[i])
			}
			slices.SortFunc(frames, func(a, b timedFrame) int {
				return cmp.Compare(a.at, b.at)
			})
			want := ruleOutputs(inputs, timedSum)
			Expect(want).To(HaveLen(253), "the model")
			live := slices.Clone(want)
			if late {
				n := slices.IndexFunc(frames, func(f timedFrame) bool {
					return f.at == 3487
				})
				Expect(frames[n+1].at).To(BeEquivalentTo(3500))
				frames[n], frames[n+1] = frames[n+1], frames[n]
				live = slices.DeleteFunc(live, func(o useOutput) bool {
					return o.stamp == 3.487
				})
				n = slices.IndexFunc(live, func(o useOutput) bool {
					return o.stamp == 3.5
				})
				Expect(live[n].value).To(BeEquivalentTo(175_076))
				live[n].value = 174_076
			}

			var (
				output = c.calculation(ctx, "use_out", "a + b")
				s      = c.streamKeys(
					ctx,
					slices.Concat(groups[0], groups[1], useRequest(output)),
				)
				began    = time.Now()
				got      []useOutput
				sent     = make([]int, len(tasks))
				received = make([]int, len(tasks))
			)
			read := func(description string, stamp float64, done func() bool) {
				GinkgoHelper()
				for !done() {
					fr := s.next("%s %v s", description, stamp)
					got = outputsOf(fr, output, got)
					for i, group := range groups {
						for _, d := range fr.Get(group[len(group)-1]).Series {
							received[i] += int(d.Len())
						}
					}
				}
			}
			has := func(stamp float64) func() bool {
				return func() bool {
					return len(got) > 0 && got[len(got)-1].stamp >= stamp
				}
			}
			for _, f := range frames {
				time.Sleep(time.Until(began.Add(
					time.Duration(f.at * float64(time.Millisecond)),
				)))
				w := writers[f.task]
				Expect(w.Write(framed(w, []telem.Series{
					telem.NewSeriesV(useStamp(f.at / 1000)), telem.NewSeries(f.values),
				}, groups[f.task]))).To(BeTrue())
				sent[f.task]++
				read("no input at", f.at/1000, func() bool {
					return slices.Equal(received, sent)
				})
				if late && f.at == 3500 {
					read("no output at", 3.5, has(3.5))
				}
			}
			last := want[len(want)-1].stamp
			read("no output at", last, has(last))
			for _, w := range writers {
				Expect(w.Close()).To(Succeed())
			}
			// The calculation can load the first frames together.
			started := func(outputs []useOutput) []useOutput {
				return slices.DeleteFunc(slices.Clone(outputs), func(o useOutput) bool {
					return o.stamp < 1
				})
			}
			Expect(firstDifference(started(got), started(live))).To(BeEmpty(), "live")
			Expect(firstDifference(c.history(ctx, output, 0, last), want)).
				To(BeEmpty(), "history")
		},
		Entry("while each sample comes in order", SpecTimeout(time.Minute), false),
		Entry("while one comes after the lead", SpecTimeout(time.Minute), true),
	)
})
