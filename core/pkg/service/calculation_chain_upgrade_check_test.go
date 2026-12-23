// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a chain of calculations in a folder after an upgrade", func() {
	// Each calculation has the index of its own that a v0.62 Core gave it.
	const (
		inputTime = iota
		otherTime
		innerTime
		middleTime
		outerTime
		a
		b
		c
		inner
		middle
		outer
	)
	names := []string{
		"input_time", "other_time", "inner_time", "middle_time", "outer_time",
		"a", "b", "c", "inner", "middle", "outer",
	}
	calculations := map[int]string{
		inner:  "return a + b",
		middle: "return inner * 2",
		outer:  "return middle + c",
	}
	clocks := map[int]int{
		a: inputTime, b: inputTime, c: otherTime,
		inner: innerTime, middle: middleTime, outer: outerTime,
	}

	It("Should pick no primary, and give live values of each level on its clock", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		chs := storeV062(ctx, n, names, func(cs []channelv1.Channel) {
			for i := range cs[:a] {
				cs[i].DataType = telem.TimestampT
				cs[i].IsIndex = true
				cs[i].LocalIndex = cs[i].LocalKey
			}
			for i, clock := range clocks {
				cs[i].LocalIndex = cs[clock].LocalKey
				cs[i].Group = &plant.Key
				cs[i].Expression = calculations[i]
			}
		}, plant)
		l := MustOpenContext(layer.Open(ctx, n))
		StartRun(l.Run)
		key := func(i int) channel.Key { return chs[i].Key() }
		for output := range calculations {
			Expect(calculationOf(ctx, n, l.Calculation, key(output)).Primary).
				To(BeNil(), names[output])
		}
		// A calculation of several inputs has a clock of its own, and one of a single
		// input has the clock of that input.
		outputClocks := map[channel.Key]channel.Key{
			key(inner):  compiler.OwnClock(key(inner)),
			key(middle): compiler.OwnClock(key(inner)),
			key(outer):  compiler.OwnClock(key(outer)),
		}
		Expect(MustSucceed(l.Calculation.Clocks(
			ctx, n.DB, channel.Keys{key(inner), key(middle), key(outer)},
		))).To(Equal(outputClocks))

		streamer := MustSucceed(l.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys: channel.Keys{
				key(inner), key(middle), key(outer), key(inputTime), key(otherTime),
			},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())

		keys := channel.Keys{key(inputTime), key(a), key(b), key(otherTime), key(c)}
		w := DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           keys,
			Start:          telem.Now().Add(-telem.Minute),
			ControlSubject: control.Subject{Name: "input"},
		})))
		// c has a clock that is 10 seconds behind, so an output at its stamps shows.
		const behind = 10 * telem.Second
		got := make(map[int][]float32)
		// sent holds the stamps that each output can have: those of its inputs.
		sent := make(map[int][]telem.TimeStamp)
		// collect adds the values of fr to got, and checks that each has a stamp of an
		// input.
		collect := func(fr framer.Frame) {
			GinkgoHelper()
			for output := range calculations {
				for _, s := range fr.Get(key(output)).Series {
					got[output] = append(got[output], s.Unmarshal[float32]()...)
					clock := channel.Key(s.Clock)
					Expect(clock).To(Equal(outputClocks[key(output)]), names[output])
					bounds := s.AlignmentBounds()
					var stamps []telem.TimeStamp
					for _, t := range fr.Get(clock).Series {
						held := t.AlignmentBounds()
						if held.Lower <= bounds.Lower && bounds.Upper <= held.Upper {
							stamps = t.Unmarshal[telem.TimeStamp]()
						}
					}
					Expect(stamps).ToNot(BeEmpty(), "the stamps of %s", names[output])
					Expect(sent[output]).To(ContainElements(stamps), names[output])
				}
			}
		}
		// A virtual channel stores no sample, so a sample from before a calculation
		// reads its inputs is lost.
		Eventually(func(g Gomega) {
			now := telem.Now()
			sent[inner] = append(sent[inner], now)
			sent[middle] = append(sent[middle], now)
			sent[outer] = append(sent[outer], now, now.Add(-behind))
			g.Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(now),
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV[float32](2),
				telem.NewSeriesV(now.Add(-behind)),
				telem.NewSeriesV[float32](4),
			}))).To(BeTrue())
			for more := true; more; more = len(responses.Outlet()) > 0 {
				var res framer.StreamerResponse
				g.Eventually(responses.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				collect(res.Frame)
			}
			for output := range calculations {
				g.Expect(got[output]).
					ToNot(BeEmpty(), "live values of %s", names[output])
			}
		}, 15*time.Second).Should(Succeed())
		Expect(got[inner]).To(HaveEach(float32(3)))
		Expect(got[middle]).To(HaveEach(float32(6)))
		Expect(got[outer]).To(HaveEach(float32(10)))
	})
})
