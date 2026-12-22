// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package purge_test

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Purge beside a skipped directory", func() {
	It("Should purge another channel, list a skipped directory that holds an old "+
		"data file, and purge it by its key", func(ctx SpecContext) {
		dir := createKept(ctx)
		skipped := filepath.Join(dir, "cesium", "77")
		Expect(os.Mkdir(skipped, 0o700)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(skipped, "1.domain"),
			[]byte{1, 2, 3, 4},
			0o600,
		)).To(Succeed())
		Expect(MustSucceed(runPurge(dir, "12"))).
			To(ContainSubstring("Removed the data of channel 12."))
		Expect(MustSucceed(runPurge(dir))).To(SatisfyAll(
			MatchRegexp(`(?m)^77 +4$`),
			ContainSubstring("Storage reported: channel <77>"),
			Not(MatchRegexp(`(?m)^12 `)),
		))
		Expect(MustSucceed(runPurge(dir, "77"))).
			To(ContainSubstring("Removed the data of channel 77."))
		Expect(skipped).ToNot(BeAnExistingFile())
		Expect(MustSucceed(runPurge(dir))).
			To(ContainSubstring("No channel holds data without a channel record."))
	})
})

var _ = Describe("Purge of data that the pointer log wrote", func() {
	It("Should list the data of an index and its data channel, remove it, and "+
		"list nothing after", func(ctx SpecContext) {
		dir := MustSucceed(os.MkdirTemp("", "synnax-purge"))
		DeferCleanup(func() { Expect(os.RemoveAll(dir)).To(Succeed()) })
		l := MustSucceed(storage.OpenLayer(
			ctx,
			storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.0.0",
				LogFileSize: LogFileSize,
			},
		))
		stop := StartRun(l.Run)
		keys := []cesium.ChannelKey{12, 13}
		w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    12,
			Start:    telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      12,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: 13, Index: 12, DataType: telem.Float64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(l.Close(ctx)).To(Succeed())
		Expect(MustSucceed(runPurge(dir))).To(SatisfyAll(
			MatchRegexp(`(?m)^12 +\d+$`),
			MatchRegexp(`(?m)^13 +\d+$`),
		))
		removed := make(chan string, 1)
		go func() {
			defer GinkgoRecover()
			removed <- MustSucceed(runPurge(dir, "12", "13"))
		}()
		Eventually(removed, 30*time.Second).
			Should(Receive(Equal("Removed the data of channels 12 and 13.\n")))
		Expect(MustSucceed(runPurge(dir))).
			To(ContainSubstring("No channel holds data without a channel record."))
	})
})
