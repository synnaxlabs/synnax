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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gmeasure"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// SCRATCH, never merged: segments of their own, counted before the clock starts.
var _ = Describe("MEASURE", func() {
	DescribeTable(
		"Should time the size and the oldest sample",
		func(ctx SpecContext, channels, segments int) {
			fs := xfs.NewMem()
			db := MustSucceed(cesium.Open(
				ctx, "", cesium.WithFS(fs), cesium.WithFileSizeCap(1),
			))
			StartRun(db.Run)
			keys := make([]cesium.ChannelKey, channels)
			types := make(map[cesium.ChannelKey]telem.DataType, channels)
			series := make([]telem.Series, channels)
			for i := range keys {
				keys[i] = cesium.ChannelKey(i + 1)
				types[keys[i]] = telem.Int64T
				series[i] = telem.NewSeriesV[int64](1, 2, 3)
			}
			types[keys[0]] = telem.TimestampT
			began := time.Now()
			for s := range segments {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys, Clock: keys[0], Types: types,
				}))
				at := telem.TimeStamp(1 + 100*s)
				series[0] = telem.NewSeriesSecondsTSV(at, at+1, at+2)
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				if s%10 == 9 {
					fmt.Printf("MEASURE %d x %d: %d done after %v\n",
						channels, segments, s+1, time.Since(began))
				}
			}
			for _, key := range []cesium.ChannelKey{keys[1], keys[channels-1]} {
				files := MustSucceed(fs.List(fmt.Sprint(key)))
				fmt.Printf("MEASURE channel %d has %d files\n", key, len(files))
				Expect(len(files)).To(BeNumerically(">=", segments-1))
			}
			e := gmeasure.NewExperiment(fmt.Sprintf("%d x %d", channels, segments))
			for range 10 {
				e.MeasureDuration("size and oldest sample", func() {
					u := MustSucceed(db.DiskUsage(ctx, keys))
					Expect(u.Channels[keys[channels-1]].Stored.Start).
						To(Equal(telem.SecondTS))
				})
			}
			fmt.Println("MEASURE\n" + e.String())
		},
		Entry(
			"a tenth of the channels, a tenth of the segments",
			SpecTimeout(8*time.Minute),
			1_000,
			10,
		),
		Entry("a tenth of the channels", SpecTimeout(8*time.Minute), 1_000, 100),
		Entry("a tenth of the segments", SpecTimeout(8*time.Minute), 10_000, 10),
		Entry("the whole size", SpecTimeout(6*time.Minute), 10_000, 100),
	)
})
