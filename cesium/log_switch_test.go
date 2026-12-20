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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Timed switch of the pointer log", func() {
	It("Should switch a log that holds an entry a day after the last switch, and seal "+
		"an unheld segment older than 7 days", func(ctx SpecContext) {
		start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		clock := timetestutil.NewClock(start)
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, mem, cesium.WithPointerLog(), cesium.WithClock(clock))
		awaitSwitchArmed(clock)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		session := func(ctx context.Context, stamp telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    stamp,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries([]telem.TimeStamp{stamp}),
				telem.NewSeriesV[int64](1),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		count := func(dir, suffix string) int {
			GinkgoHelper()
			infos := MustSucceed(mem.List(dir))
			return len(lo.Filter(infos, func(info xfs.FileInfo, _ int) bool {
				return strings.HasSuffix(info.Name(), suffix)
			}))
		}
		first := telem.NewTimeStamp(start)
		session(ctx, first)
		session(ctx, first+telem.SecondTS)
		Expect(count(strconv.Itoa(int(data)), ".seg")).To(Equal(1))
		heads := count("", ".head")
		clock.Advance(8 * 24 * time.Hour)
		Eventually(func() int { return count("", ".head") }).ShouldNot(Equal(heads))
		session(ctx, first+2*telem.SecondTS)
		Expect(count(strconv.Itoa(int(data)), ".seg")).To(Equal(2))
	})
})
