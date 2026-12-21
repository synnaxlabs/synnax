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
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a crash while a call of a read holds a deleted key", func() {
	dir := strconv.Itoa(int(breakData))
	breakTypes := testutil.Types(
		testutil.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T},
	)
	keysOf := func(db *cesium.DB) []cesium.ChannelKey {
		GinkgoHelper()
		stored := MustSucceed(db.Keys())
		keys := make([]cesium.ChannelKey, len(stored))
		for i, k := range stored {
			keys[i] = k.Key
		}
		return keys
	}
	writeIdx := func(ctx context.Context, db *cesium.DB, s telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{breakIdx},
			Clock:    breakIdx,
			Start:    s * telem.SecondTS,
			Types:    breakTypes,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{breakIdx},
			[]telem.Series{telem.NewSeriesSecondsTSV(s)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	open := func(ctx context.Context, disk xfs.FS, opts ...cesium.Option) *cesium.DB {
		GinkgoHelper()
		return openDBOnFS(ctx, disk, append([]cesium.Option{
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		}, opts...)...)
	}

	DescribeTable("Should remove the files and the directory of the key at the next "+
		"Open, list only its index, and create the key again empty", func(
		ctx SpecContext,
		covered bool,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := open(ctx, disk)
		stop := StartRun(db.Run)
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		// A read holds the files of a key only during a call, so the crash comes
		// during one.
		var image *fault.FS
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(fr cesium.Frame) error {
			Expect(fr.Get(breakData).Len()).To(BeEquivalentTo(3))
			Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.Keys()).To(ConsistOf(
				SatisfyAll(HaveField("Key", breakIdx), HaveField("Deleted", false)),
				cesium.StoredKey{Key: breakData, Deleted: true},
			))
			if covered {
				// Two commits of the index make the log cover the record of the
				// Delete, and every write reaches the disk.
				writeIdx(ctx, db, 20)
				writeIdx(ctx, db, 21)
				disk.Writeback()
			}
			Expect(
				MustSucceed(disk.Exists(dir)),
			).To(BeTrue(), "the call holds the files")
			image = MustSucceed(disk.Crash(fault.CrashConfig{}))
			return nil
		})).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())

		var (
			mu     sync.Mutex
			failed []error
		)
		re := open(ctx, image, cesium.WithErrorHandler(func(err error) {
			mu.Lock()
			defer mu.Unlock()
			failed = append(failed, err)
		}))
		stopRe := StartRun(re.Run)
		DeferCleanup(func(ctx SpecContext) {
			stopRe()
			Expect(re.Close(ctx)).To(Succeed())
		})
		Eventually(func() []cesium.ChannelKey { return keysOf(re) }).
			Should(Equal([]cesium.ChannelKey{breakIdx}))
		Eventually(image.Exists).WithArguments(dir).Should(BeFalse())
		Eventually(func() error {
			w, err := re.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{breakIdx, breakData},
				Clock:    breakIdx,
				Start:    100 * telem.SecondTS,
				Types:    breakTypes,
			})
			if err != nil {
				return err
			}
			return w.Close(ctx)
		}).Should(Succeed())
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, breakData))
		Expect(fr.Get(breakData).Len()).To(BeZero())
		mu.Lock()
		Expect(slices.Clone(failed)).To(BeEmpty())
		mu.Unlock()
	},
		Entry("at a crash right after the Delete returns", false),
		Entry("at a crash after the log covers the Delete", true),
	)
})
