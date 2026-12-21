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
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errCutShortSync = errors.New("sync refused for the cut-short check")

// cutShortSyncFS refuses the first sync of its root after the removal of target, and
// leaves the removal not durable, as a failed sync of the disk does.
type cutShortSyncFS struct {
	xfs.FS
	dir, target string
	removed     *atomic.Bool
}

func (f cutShortSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

func (f cutShortSyncFS) Remove(name string) error {
	err := f.FS.Remove(name)
	if err == nil && path.Join(f.dir, name) == f.target {
		f.removed.Store(true)
	}
	return err
}

func (f cutShortSyncFS) SyncDir(name string) error {
	if path.Join(f.dir, name) == "" && f.removed.Swap(false) {
		return errCutShortSync
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Check: a crash after Open fails to sync the removal of a cut-short "+
	"directory", func() {
	dir := strconv.Itoa(int(breakData))
	keysOf := func(db *cesium.DB) []cesium.ChannelKey {
		GinkgoHelper()
		stored := MustSucceed(db.Keys())
		keys := make([]cesium.ChannelKey, len(stored))
		for i, k := range stored {
			keys[i] = k.Key
		}
		slices.Sort(keys)
		return keys
	}
	read := func(ctx context.Context, db *cesium.DB, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		var got []int64
		for _, s := range fr.Get(key).Series {
			if key == breakIdx {
				for _, ts := range s.Unmarshal[telem.TimeStamp]() {
					got = append(got, int64(ts/telem.SecondTS))
				}
				continue
			}
			got = append(got, s.Unmarshal[int64]()...)
		}
		return got
	}
	writeIdx := func(ctx context.Context, db *cesium.DB, s telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{breakIdx},
			Clock:    breakIdx,
			Start:    s * telem.SecondTS,
			Types: testutil.Types(testutil.Channel{
				Key:      breakIdx,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{breakIdx},
			[]telem.Series{telem.NewSeriesSecondsTSV(s)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// open opens db on fs and returns the errors that db sends to its error handler.
	open := func(ctx context.Context, fs xfs.FS) (*cesium.DB, func() []error) {
		GinkgoHelper()
		var (
			mu     sync.Mutex
			failed []error
		)
		db := openDBOnFS(
			ctx,
			fs,
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				failed = append(failed, err)
			}),
		)
		return db, func() []error {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(failed)
		}
	}
	// cutShort returns the image of a crash during a call of a read, where the
	// directory of breakData holds the segments of the deleted key and no channel file.
	cutShort := func(ctx context.Context) *fault.FS {
		GinkgoHelper()
		disk := MustSucceed(fault.New(fault.Config{}))
		db, _ := open(ctx, disk)
		stop := StartRun(db.Run)
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var image *fault.FS
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
			Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{breakData})).To(Succeed())
			Expect(db.Keys()).To(ConsistOf(
				SatisfyAll(HaveField("Key", breakIdx), HaveField("Deleted", false)),
				cesium.StoredKey{Key: breakData, Deleted: true},
			))
			Eventually(disk.Exists).
				WithArguments(path.Join(dir, "channel")).
				Should(BeFalse())
			image = MustSucceed(disk.Crash(fault.CrashConfig{
				DataSurvivalRate:  1,
				EntrySurvivalRate: 1,
			}))
			return nil
		})).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(MustSucceed(image.Exists(dir))).To(BeTrue(), "the call held the files")
		Expect(MustSucceed(image.Exists(path.Join(dir, "channel")))).To(BeFalse())
		return image
	}
	// The directory holds no data, so its failed sync is a failed clean.
	cleanFailed := Satisfy(func(err error) bool {
		return errors.Is(err, cesium.ErrCleanFailed) &&
			!errors.Is(err, cesium.ErrRemoveFailed)
	})

	DescribeTable("Should remove the directory at the next Open of each crash image, "+
		"keep the samples of each other key, and keep the removal durable", func(
		ctx SpecContext,
		after func(context.Context, *cesium.DB),
		keys []cesium.ChannelKey,
		idx []int64,
		data []int64,
	) {
		disk := cutShort(ctx)
		crash := func() []*fault.FS {
			GinkgoHelper()
			images := make([]*fault.FS, len(restoreCrashes))
			for i, cfg := range restoreCrashes {
				images[i] = MustSucceed(disk.Crash(cfg))
			}
			return images
		}
		db, failed := open(ctx, cutShortSyncFS{
			FS:      disk,
			target:  dir,
			removed: &atomic.Bool{},
		})
		// The first root sync of Run makes the removal durable, so a crash before Run
		// starts is the one that finds the directory again.
		var images []*fault.FS
		if after == nil {
			images = crash()
		}
		stop := StartRun(db.Run)
		Eventually(failed).Should(ConsistOf(
			SatisfyAll(MatchError(errCutShortSync), cleanFailed),
		))
		Expect(MustSucceed(disk.Exists(dir))).To(BeFalse())
		Expect(keysOf(db)).To(Equal([]cesium.ChannelKey{breakIdx}))
		if after != nil {
			after(ctx, db)
			images = crash()
		}
		Expect(keysOf(db)).To(Equal(keys))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		if after == nil {
			// The first image keeps only what is durable.
			Expect(MustSucceed(images[0].Exists(dir))).To(BeTrue())
		}
		for i, image := range images {
			By("the crash image of " + strconv.Itoa(i))
			re, reFailed := open(ctx, image)
			// A crash right after the Open, before Run, keeps what the Open removed.
			kept := MustSucceed(image.Crash(fault.CrashConfig{}))
			if data == nil {
				Expect(MustSucceed(image.Exists(dir))).To(BeFalse())
				Expect(MustSucceed(kept.Exists(dir))).To(BeFalse(),
					"the removal at the Open is durable")
			}
			stopRe := StartRun(re.Run)
			Expect(keysOf(re)).To(Equal(keys))
			Expect(read(ctx, re, breakIdx)).To(Equal(idx))
			if data != nil {
				Expect(read(ctx, re, breakData)).To(Equal(data))
			}
			stopRe()
			Expect(re.Close(ctx)).To(Succeed())
			Expect(reFailed()).To(BeEmpty())
			again, againFailed := open(ctx, kept)
			stopAgain := StartRun(again.Run)
			Expect(keysOf(again)).To(Equal(keys))
			Expect(read(ctx, again, breakIdx)).To(Equal(idx))
			if data != nil {
				Expect(read(ctx, again, breakData)).To(Equal(data))
			}
			stopAgain()
			Expect(again.Close(ctx)).To(Succeed())
			Expect(againFailed()).To(BeEmpty())
		}
	},
		Entry("at a crash right after the Open",
			nil,
			[]cesium.ChannelKey{breakIdx},
			[]int64{10, 11, 12},
			nil,
		),
		Entry("at a crash after a write to the index",
			func(ctx context.Context, db *cesium.DB) { writeIdx(ctx, db, 30) },
			[]cesium.ChannelKey{breakIdx},
			[]int64{10, 11, 12, 30},
			nil,
		),
		Entry("at a crash after the key is created again and written",
			func(ctx context.Context, db *cesium.DB) {
				breakWrite(ctx, db, 40, 41)
			},
			[]cesium.ChannelKey{breakIdx, breakData},
			[]int64{10, 11, 12, 40, 41},
			[]int64{40, 41},
		),
	)
})
