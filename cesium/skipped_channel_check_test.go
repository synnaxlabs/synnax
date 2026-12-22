// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"path"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: a leftover channel file that fails its check", func() {
	It("Should keep the data of the key next to its segments, and report no "+
		"error", func(ctx SpecContext) {
		fs := MustSucceed(fault.New(fault.Config{}))
		idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		var (
			mu       sync.Mutex
			reported []error
		)
		open := func(clock *timetestutil.Clock) *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reported = append(reported, err)
				}),
			))
		}
		clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
		db := open(clock)
		stop := StartRun(db.Run)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Float64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		// A switch puts the segments of both keys in a head.
		Eventually(clock.Pending).Should(BeNumerically(">", 0))
		clock.Advance(25 * time.Hour)
		Eventually(func() error {
			_, _, err := checkpoint.Read(fs, 2)
			return err
		}).Should(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())

		name := path.Join(channelKeyToPath(data), "channel")
		Expect(xfs.WriteFile(fs, name, []byte("not a channel"))).To(Succeed())

		db = open(timetestutil.NewClock(time.Unix(2_000_000, 0)))
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		mu.Lock()
		Expect(reported).To(BeEmpty())
		mu.Unlock()
		Expect(MustSucceed(db.Keys())).To(ConsistOf(
			HaveField("Key", idx),
			HaveField("Key", data),
		))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		values := make([]float64, 0, 3)
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Unmarshal[float64]()...)
		}
		Expect(values).To(Equal([]float64{1, 2, 3}))
	})
})
