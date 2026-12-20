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
	"context"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: a torn key in a clock segment that the head names", func() {
	It("Should cut the other keys over a torn Commit after a switch of the log", func(
		ctx SpecContext,
	) {
		stamp := func(i int) telem.TimeStamp {
			return telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
		}
		idx, data, late := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data, late}
		fs := xfs.NewMem()
		timer := timetestutil.NewClock(time.Unix(1_000_000, 0))
		db := openDBOnFS(ctx, fs, cesium.WithPointerLog(), cesium.WithClock(timer))
		stop := StartRun(db.Run)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    stamp(0),
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: late, Index: idx, DataType: telem.Int64T},
			),
		}))
		commit := func(first int) {
			GinkgoHelper()
			stamps, values := make([]telem.TimeStamp, 100), make([]int64, 100)
			for i := range stamps {
				stamps[i], values[i] = stamp(first+i), int64(first+i)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
		}
		commit(0)
		// The head of the switch names the open segments of the writer, so the replay
		// after the crash holds the second Commit and no Create of its segments.
		Eventually(timer.Pending).Should(BeNumerically(">", 0))
		timer.Advance(25 * time.Hour)
		Eventually(func() (bool, error) {
			return fs.Exists("0000000000000002.head")
		}).Should(BeTrue())
		commit(100)

		cp := xfs.NewMem()
		Expect(xfs.CopyDir(fs, cp, "")).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		dir := MustSucceed(cp.Sub(channelKeyToPath(late)))
		var names []string
		for _, info := range MustSucceed(dir.List("")) {
			if strings.HasSuffix(info.Name(), ".seg") {
				names = append(names, info.Name())
			}
		}
		Expect(names).To(HaveLen(1))
		f := MustSucceed(dir.Open(names[0], os.O_RDWR))
		Expect(MustSucceed(f.Stat()).Size()).To(Equal(int64(1600)))
		Expect(f.Truncate(0)).To(Succeed())
		Expect(f.Close()).To(Succeed())

		re := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
		for key, n := range map[cesium.ChannelKey]int{late: 0, idx: 100, data: 100} {
			fr := MustSucceed(re.Read(context.Background(), telem.TimeRangeMax, key))
			Expect(fr.Get(key).Len()).To(Equal(int64(n)), "key %d", key)
		}
	})
})
