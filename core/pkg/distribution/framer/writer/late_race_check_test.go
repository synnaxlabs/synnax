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
)

var _ = Describe("Check: a write while another writer takes control", func() {
	DescribeTable("Should not fail because the other writer held a channel",
		func(ctx SpecContext, skips, writes bool) {
			const (
				tries  = 200
				frames = 150
			)
			var (
				held, others, opens, went int
				first                     string
			)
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
				arc := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Authorities:    []control.Authority{100},
					SkipsLate:      &skips,
				}))
				done := make(chan error, 1)
				go func() {
					var err error
					for i := 0; i < frames && err == nil; i++ {
						_, err = arc.Write(of(keys, stamps.Add(8)-8, 8))
					}
					done <- err
				}()
				var err error
				for open := true; open; {
					select {
					case err = <-done:
						open = false
						continue
					default:
					}
					otherKeys := [...]channel.Keys{keys, keys[:2], keys[2:]}[opens%3]
					opens++
					name := fmt.Sprintf("other %d", opens)
					start := stamps.Add(2) - 2
					w, oErr := db.svc.Open(context.WithoutCancel(ctx), writer.Config{
						ControlSubject: control.Subject{Key: name, Name: name},
						Keys:           otherKeys,
						Start:          telem.TimeStamp(start) * telem.SecondTS,
						Authorities:    []control.Authority{200},
						SkipsLate:      &skips,
					})
					if oErr != nil {
						continue
					}
					if writes && len(otherKeys) > 1 {
						if _, oErr = w.Write(of(otherKeys, start, 2)); oErr != nil {
							others++
						}
					}
					if oErr = w.Close(); oErr != nil {
						others++
					}
				}
				switch {
				case errors.Is(err, control.ErrHeld):
					held++
					if first == "" {
						first = err.Error()
					}
					if _, err = arc.Write(of(keys, stamps.Add(8)-8, 8)); err == nil {
						went++
					}
				case err != nil:
					others++
				}
				if cErr := arc.Close(); cErr != nil && err == nil {
					others++
				}
			}
			GinkgoWriter.Printf("\nheld %d\n", held)
			fmt.Printf(
				"\nskips %t, writes %t: %d tries, %d opens, held %d, went on %d, "+
					"other errors %d\n%s\n",
				skips, writes, tries, opens, held, went, others, first,
			)
			Expect(held).To(BeZero(), first)
		},
		Entry("with the option, the other writes nothing", true, false),
		Entry("with the option, the other writes", true, true),
		Entry("without the option, the other writes nothing", false, false),
		Entry("without the option, the other writes", false, true),
	)
})
