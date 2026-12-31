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
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gmeasure"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// SCRATCH, never merged: 10,000 channels with 100 stretches of samples each.
var _ = Describe("MEASURE", func() {
	It("Should time the size and the oldest sample", func(ctx SpecContext) {
		const channels, stretches = 10_000, 100
		next := cesium.ChannelKey(channel.NewKey(1, 1_000_000))
		store := DeferClose(storagetestutil.OpenLayer(ctx, storage.LayerConfig{
			ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				clocks := make([]cesium.ChannelKey, n)
				for i := range clocks {
					clocks[i] = next
					next++
				}
				return clocks, nil
			},
		}))
		store.TS.SetRecordedClocks(nil)
		svc := MustSucceed(framer.OpenService(framer.ServiceConfig{TS: store.TS}))
		stored := make(records, channels)
		keys := make(channel.Keys, channels)
		for i := range keys {
			keys[i] = channel.NewKey(1, channel.LocalKey(i+1))
			stored[keys[i]] = channel.Channel{
				RawKey: keys[i], DataType: telem.Int64T,
			}
		}
		svc.SetChannelResolver(stored)
		svc.SetClocks(stored)
		StartRun(svc.Run)
		began := time.Now()
		for s := range stretches {
			at := telem.TimeStamp(1 + 100*s)
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				TimeGroups:     []channel.Keys{keys},
				Start:          at * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			fr := frame.NewMulti(
				channel.Keys{w.Clocks()[keys[0]]},
				[]telem.Series{telem.NewSeriesSecondsTSV(at, at+1, at+2)},
			)
			for _, key := range keys {
				fr = fr.Append(key, telem.NewSeriesV[int64](1, 2, 3))
			}
			MustSucceed(w.Write(fr))
			MustSucceed2(w.Commit())
			Expect(w.Close()).To(Succeed())
		}
		fmt.Printf("MEASURE stored in %v\n", time.Since(began))
		e := gmeasure.NewExperiment("size and oldest sample")
		for range 10 {
			e.MeasureDuration("10,000 channels", func() {
				u := MustSucceed(svc.DiskUsage(ctx, keys))
				Expect(u.Channels[uint32(keys[9_999])].Stored.Start).
					To(Equal(telem.SecondTS))
			})
			e.MeasureDuration("1,000 channels", func() {
				MustSucceed(svc.DiskUsage(ctx, keys[:1000]))
			})
		}
		fmt.Println("MEASURE\n" + e.String())
	}, SpecTimeout(8*time.Minute))
})
