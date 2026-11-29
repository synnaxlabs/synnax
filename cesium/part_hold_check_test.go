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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Part hold check", func() {
	It("Should keep the part of a frozen key while its read stays open, past the "+
		"unlinks that the switches start", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := partedDB(ctx, fs)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				Name:     "time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Name: "data", Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		writeParted(ctx, db, fs, idx, data, 2, 15)
		part := partFile(fs)
		stop()
		Expect(db.Close()).To(Succeed())

		db = partedDB(ctx, fs)
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(db.Drop(ctx, []cesium.ChannelKey{data})).To(Succeed())
		Expect(iter.SeekFirst()).To(BeTrue())
		for generation := uint64(4); generation <= 5; generation++ {
			Expect(switchLog(db, fs, generation)).To(Succeed())
			waitHead(fs, generation)
		}
		Expect(iter.SeekFirst()).To(BeTrue())
		// The unlinks run off the read on the executor, so the part must stay through
		// them, not only at the seek.
		Consistently(func() (bool, error) { return fs.Exists(part) }).
			WithTimeout(300 * time.Millisecond).
			Should(BeTrue())
		Expect(samplesOf(iter, data)).To(Equal(30))
		Expect(iter.Close()).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(part) }).Should(BeFalse())
	})
})
