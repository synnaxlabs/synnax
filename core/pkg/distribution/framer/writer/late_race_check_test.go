// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: a write while other writers take control", func() {
	DescribeTable("Should not fail because another writer held a channel",
		func(ctx SpecContext, skips, writes, fails bool, takers int) {
			const (
				tries  = 100
				frames = 150
			)
			var (
				stopped int
				mu      sync.Mutex
				first   = map[string]string{}
			)
			// note keeps the first error of each kind that who got.
			note := func(who string, err error) {
				mu.Lock()
				defer mu.Unlock()
				kind := "other"
				if errors.Is(err, control.ErrHeld) {
					kind = "held"
				} else if errors.Is(err, validate.ErrValidation) {
					kind = "validation"
				} else if errors.Is(err, control.ErrUnauthorized) {
					kind = "unauthorized"
				}
				who += " " + kind
				if _, ok := first[who]; !ok {
					first[who] = err.Error()
				}
			}
			for range tries {
				db := mustOpenLogDBOnFS(ctx, fs.NewMem())
				clock := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key: clock, IsIndex: true, DataType: telem.TimestampT,
				})).To(Succeed())
				keys := channel.Keys{channel.Key(clock)}
				for range 2 {
					key := GenerateChannelKey()
					Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
						Key:      key,
						Index:    cesium.ChannelKey(clock),
						DataType: telem.Int64T,
					})).To(Succeed())
					keys = append(keys, channel.Key(key))
				}
				// full holds samples at 1 s and at the latest time, so an open between
				// them
				// fails after it claimed the channels of the other clock.
				full := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key: full, IsIndex: true, DataType: telem.TimestampT,
				})).To(Succeed())
				before := MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "before", Name: "before"},
					Keys:           channel.Keys{channel.Key(full)},
					Start:          telem.SecondTS,
				}))
				Expect(before.Write(frame.NewMulti(
					channel.Keys{channel.Key(full)},
					[]telem.Series{telem.NewSeriesSecondsTSV(1, 1_000_000)},
				))).To(BeTrue())
				Expect(before.Close()).To(Succeed())
				// stamps gives each write its own stretch of seconds, in order.
				var stamps atomic.Int64
				stamps.Store(10)
				of := func(keys channel.Keys, first, n int64) frame.Frame {
					series := make([]telem.Series, len(keys))
					for i, key := range keys {
						values := make([]int64, n)
						times := make([]telem.TimeStamp, n)
						for j := range n {
							values[j] = first + j
							times[j] = telem.TimeStamp(first+j) * telem.SecondTS
						}
						series[i] = telem.NewSeriesV(values...)
						if key == channel.Key(clock) {
							series[i] = telem.NewSeriesV(times...)
						}
					}
					return frame.NewMulti(keys, series)
				}
				arc := MustSucceed(
					db.svc.Open(context.WithoutCancel(ctx), writer.Config{
						ControlSubject: testSubject,
						Keys:           keys,
						Authorities:    []control.Authority{100},
						SkipsLate:      &skips,
					}),
				)
				var (
					done atomic.Bool
					wg   sync.WaitGroup
				)
				for taker := range takers {
					wg.Go(func() {
						for i := 0; !done.Load(); i++ {
							otherKeys := [...]channel.Keys{
								keys, keys[:2], keys[2:],
							}[(i+taker)%3]
							if fails && i%2 == 0 {
								otherKeys = append(
									slices.Clone(otherKeys),
									channel.Key(full),
								)
							}
							name := fmt.Sprintf("other %d %d", taker, i)
							start := stamps.Add(2) - 2
							w, err := db.svc.Open(
								context.WithoutCancel(ctx),
								writer.Config{
									ControlSubject: control.Subject{
										Key: name, Name: name,
									},
									Keys:  otherKeys,
									Start: telem.TimeStamp(start) * telem.SecondTS,
									Authorities: []control.Authority{
										control.Authority(200 + taker),
									},
									SkipsLate: &skips,
								},
							)
							if err != nil {
								note("open", err)
								continue
							}
							if writes && len(otherKeys) > 1 {
								_, err = w.Write(of(otherKeys, start, 2))
							}
							if err != nil {
								note("taker", err)
							}
							if cErr := w.Close(); cErr != nil && err == nil {
								note("taker close", cErr)
							}
						}
					})
				}
				var err error
				for i := 0; i < frames && err == nil; i++ {
					_, err = arc.Write(of(keys, stamps.Add(8)-8, 8))
				}
				done.Store(true)
				wg.Wait()
				if err != nil {
					note("arc", err)
					stopped++
				}
				if cErr := arc.Close(); cErr != nil && err == nil {
					note("arc close", cErr)
				}
			}
			Expect(first).ToNot(HaveKey(HaveSuffix("held")))
			if fails {
				Expect(first).To(HaveKey("open validation"))
			}
			if skips {
				Expect(stopped).To(BeZero(), "%v", first)
			}
		},
		Entry("with the option, one takes and writes nothing", true, false, false, 1),
		Entry("with the option, one takes and writes", true, true, false, 1),
		Entry("with the option, two take and write", true, true, false, 2),
		Entry("with the option, two take and write, half fail", true, true, true, 2),
		Entry("with the option, three take and write nothing", true, false, false, 3),
		Entry("without the option, one takes and writes", false, true, false, 1),
		Entry("without the option, two take and write", false, true, false, 2),
		Entry("without the option, two take, half fail", false, true, true, 2),
	)
})
