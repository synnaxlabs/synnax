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

// SCRATCH, never merged: 10,000 channels with 100 segments each.
var _ = Describe("MEASURE", func() {
	It("Should time the size and the oldest sample", func(ctx SpecContext) {
		const channels, segments = 10_000, 100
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
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys, Clock: keys[0], Types: types,
		}))
		for s := range segments {
			at := telem.TimeStamp(1 + 100*s)
			series[0] = telem.NewSeriesSecondsTSV(at, at+1, at+2)
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		dirs := MustSucceed(fs.List(""))
		fmt.Printf("MEASURE stored in %v, %d folders\n", time.Since(began), len(dirs))
		for _, d := range dirs {
			if d.IsDir() {
				in := MustSucceed(fs.List(d.Name()))
				fmt.Printf("MEASURE %s holds %d files\n", d.Name(), len(in))
				break
			}
		}
		e := gmeasure.NewExperiment("size and oldest sample")
		for range 10 {
			e.MeasureDuration("10,000 channels", func() {
				u := MustSucceed(db.DiskUsage(ctx, keys))
				Expect(u.Channels[keys[9_999]].Stored.Start).To(Equal(telem.SecondTS))
			})
			e.MeasureDuration("1,000 channels", func() {
				MustSucceed(db.DiskUsage(ctx, keys[:1000]))
			})
		}
		fmt.Println("MEASURE\n" + e.String())
	}, SpecTimeout(8*time.Minute))
})
