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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// regroup is what a change of the table can use while the first streams are open.
type regroup struct {
	// open opens a stream of keys that is read until the returned function closes it.
	open func(keys ...channel.Key) func()
	// stall opens a stream of keys that nothing reads until it closes.
	stall func(keys ...channel.Key) func()
	// rename renames the channel with key.
	rename func(key channel.Key, name string)
	// edit sets the expression of the calculation that writes key.
	edit func(key channel.Key, expression string)
	// first and second hold calculations that read the first and the second input.
	first, second []channel.Key
	// both reads a calculation of each input, so its group is the join of theirs.
	both channel.Key
	// moving is a streamed calculation that has the same values when it reads one * 2
	// and when it reads two / 5.
	moving channel.Key
}

// Each entry writes two inputs with one sample in each frame, and changes the live
// calculations meanwhile. A stream of each input is open from before the first sample
// until after the last one, so it must get each value once and in order.
var _ = Describe("Check: live calculations while others change", func() {
	DescribeTable(
		"Should give each value once and in order, and keep the running averages",
		func(ctx SpecContext, change func(r regroup)) {
			const samples = 1500
			var (
				n       = testutil.NewNode(ctx)
				cfg     = newFramerConfig(ctx, n)
				svc     = MustOpen(framer.OpenService(ctx, cfg))
				creator = calctestutil.Creator{
					DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
				}
				create = func(ch channel.Channel) channel.Channel {
					GinkgoHelper()
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
				names = make(map[channel.Key]string)
				calc  = func(
					name, expression string, operations ...calculation.Operation,
				) channel.Key {
					GinkgoHelper()
					ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: name, Expression: "return " + expression,
						Operations: operations,
					}))
					names[ch.Key()] = name
					return ch.Key()
				}
				attach = func(keys channel.Keys) (
					confluence.Outlet[framer.StreamerResponse], func(),
				) {
					GinkgoHelper()
					s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
						Keys: keys, SendOpenAck: true,
					}))
					sCtx, cancel := signal.Isolated()
					inlet, outlet := confluencetestutil.Attach(s)
					s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					Eventually(outlet.Outlet()).Should(Receive())
					return outlet, func() {
						inlet.Close()
						for range outlet.Outlet() {
						}
						Expect(sCtx.Wait()).To(Succeed())
						cancel()
					}
				}
				average = calculation.Operation{Variant: calculation.AvgOperation{}}
			)
			StartRun(svc.Run)
			var (
				indexes, inputs [2]channel.Channel
				keys            channel.Keys
				streams         [2]confluence.Outlet[framer.StreamerResponse]
				ends            [2]func()
				got             = make(map[channel.Key][]float64)
				want            = make(map[channel.Key]func(i int) float64)
				streamed        [2]channel.Keys
				r               regroup
			)
			for i, name := range []string{"one", "two"} {
				indexes[i] = create(channel.Channel{
					Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
				})
				inputs[i] = create(channel.Channel{
					Name:       name,
					DataType:   telem.Float64T,
					LocalIndex: indexes[i].LocalKey,
				})
				keys = append(keys, indexes[i].Key(), inputs[i].Key())
				scale := float64(1 + 9*i)
				double := calc(name+"_double", name+" * 2")
				mean := calc(name+"_mean", name+" * 1", average)
				nested := calc(name+"_nested", name+"_double + 1")
				want[double] = func(k int) float64 { return 2 * scale * float64(k) }
				want[nested] = func(k int) float64 { return 2*scale*float64(k) + 1 }
				want[mean] = func(k int) float64 { return scale * float64(k+1) / 2 }
				streamed[i] = channel.Keys{double, mean, nested}
				others := []channel.Key{
					calc(name+"_other", name+" + 7"),
					calc(name+"_third", name+" + 9"),
				}
				if i == 0 {
					r.first = others
				} else {
					r.second = others
				}
			}
			r.both = calc("both", "one_double + two_double")
			r.moving = calc("moving", "one * 2")
			want[r.moving] = func(k int) float64 { return 2 * float64(k) }
			streamed[0] = append(streamed[0], r.moving)
			r.open = func(keys ...channel.Key) func() {
				GinkgoHelper()
				outlet, end := attach(keys)
				done := make(chan struct{})
				go func() {
					defer close(done)
					for range outlet.Outlet() {
					}
				}()
				return func() { end(); <-done }
			}
			r.stall = func(keys ...channel.Key) func() {
				GinkgoHelper()
				_, end := attach(keys)
				return end
			}
			r.rename = func(key channel.Key, name string) {
				GinkgoHelper()
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return cfg.Channel.NewWriter(tx).Rename(ctx, key, name, false)
				})).To(Succeed())
			}
			r.edit = func(key channel.Key, expression string) {
				GinkgoHelper()
				Expect(creator.Apply(ctx, key, calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{
						Expression: "return " + expression,
					},
				))).To(Succeed())
			}
			for i := range streams {
				streams[i], ends[i] = attach(streamed[i])
			}
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				Start: telem.SecondTS, Keys: keys, ControlSubject: testSubject,
			}))
			changed := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(changed)
				time.Sleep(100 * time.Millisecond)
				change(r)
			}()
			take := func(res framer.StreamerResponse) {
				for key := range want {
					for _, s := range res.Frame.Get(key).Series {
						got[key] = append(got[key], s.Unmarshal[float64]()...)
					}
				}
			}
			drain := func(d time.Duration) (idle bool) {
				select {
				case res := <-streams[0].Outlet():
					take(res)
				case res := <-streams[1].Outlet():
					take(res)
				case <-time.After(d):
					return true
				}
				return false
			}
			for k := 1; k <= samples; k++ {
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV(telem.TimeStamp(k) * telem.SecondTS),
					telem.NewSeriesV(float64(k)),
					telem.NewSeriesV(telem.TimeStamp(k) * telem.SecondTS),
					telem.NewSeriesV(float64(10 * k)),
				}))).To(BeTrue())
				for !drain(time.Millisecond) {
				}
			}
			Eventually(changed, 30*time.Second).Should(BeClosed())
			for !drain(2 * time.Second) {
			}
			Expect(w.Close()).To(Succeed())
			for _, end := range ends {
				end()
			}
			var faults []string
			for _, set := range streamed {
				for _, key := range set {
					values := got[key]
					if len(values) != samples {
						faults = append(faults, fmt.Sprintf(
							"%s has %d values, not %d",
							names[key],
							len(values),
							samples,
						))
					}
					for k, v := range values {
						if e := want[key](k + 1); math.Abs(v-e) > 1e-6*math.Abs(e) {
							faults = append(faults, fmt.Sprintf(
								"%s: value %d is %v, not %v", names[key], k+1, v, e,
							))
							break
						}
					}
				}
			}
			Expect(faults).To(BeEmpty(), strings.Join(faults, "\n"))
		},
		Entry("when nothing changes", SpecTimeout(time.Minute), func(regroup) {}),
		Entry("when streams of others open and close many times",
			SpecTimeout(time.Minute), func(r regroup) {
				for range 10 {
					one, two := r.open(r.first[0]), r.open(r.second...)
					one()
					r.open(r.first[1])()
					two()
				}
			}),
		Entry("when a stream joins the two groups and closes",
			SpecTimeout(time.Minute), func(r regroup) {
				for range 5 {
					r.open(r.both)()
				}
			}),
		Entry("when others are renamed", SpecTimeout(time.Minute), func(r regroup) {
			end := r.open(r.first[0], r.second[0])
			for i := range 6 {
				r.rename(r.first[0], fmt.Sprintf("one_renamed_%d", i))
				r.rename(r.second[0], fmt.Sprintf("two_renamed_%d", i))
			}
			end()
		}),
		Entry("when the expression of another changes", SpecTimeout(time.Minute),
			func(r regroup) {
				end := r.open(r.first[0], r.second[0])
				for i := range 6 {
					r.edit(r.first[0], fmt.Sprintf("one + %d", i))
					r.edit(r.second[0], fmt.Sprintf("one + two + %d", i))
					r.edit(r.second[0], fmt.Sprintf("two + %d", i))
				}
				end()
			}),
		Entry("when a streamed calculation moves to the group of another input",
			SpecTimeout(time.Minute), func(r regroup) {
				for range 6 {
					r.edit(r.moving, "two / 5")
					time.Sleep(50 * time.Millisecond)
					r.edit(r.moving, "one * 2")
					time.Sleep(50 * time.Millisecond)
				}
			}),
		Entry("when another stream reads nothing", SpecTimeout(time.Minute),
			func(r regroup) {
				end := r.stall(r.first[0], r.second[0], r.both)
				time.Sleep(time.Second)
				r.open(r.first[1])()
				end()
			}),
	)
})
