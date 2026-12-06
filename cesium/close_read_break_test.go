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
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Break: a read of a deleted key that ends after Close", func() {
	dir := strconv.Itoa(int(breakData))
	// files returns the names in the directory of the deleted key, or nil when it is
	// gone.
	files := func(fs xfs.FS) ([]string, error) {
		infos, err := fs.List(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		names := make([]string, 0, len(infos))
		for _, info := range infos {
			names = append(names, info.Name())
		}
		return names, err
	}
	writeIdx := func(ctx context.Context, db *cesium.DB, s telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{breakIdx},
			Clock:    breakIdx,
			Start:    s * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{breakIdx},
			[]telem.Series{telem.NewSeriesSecondsTSV(s)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}

	DescribeTable("Should remove no file of the key after Close returns, and leave "+
		"the key for the next Open to remove", func(ctx SpecContext, covered bool) {
		fs := xfs.NewMem()
		var work sync.WaitGroup
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithExecutor(func(f func()) { work.Go(f) }),
		))
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T},
		)).To(Succeed())
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(breakData).Len()).To(BeEquivalentTo(3))
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Eventually(func() int { return len(MustSucceed(db.Keys())) }).Should(Equal(1))
		if covered {
			// Two commits of the index make the log cover the record of the Delete.
			writeIdx(ctx, db, 20)
			writeIdx(ctx, db, 21)
		}
		held := MustSucceed(files(fs))
		Expect(held).ToNot(BeEmpty(), "the files of a segment a read holds")
		stop()
		Expect(db.Close()).To(Succeed())
		Expect(files(fs)).To(Equal(held), "a file went during Close")
		Expect(iter.Close()).To(Succeed())
		done := make(chan struct{})
		go func() { work.Wait(); close(done) }()
		Eventually(done).Should(BeClosed())
		Expect(files(fs)).To(Equal(held), "a file went after Close returned")
		re := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stopRe := StartRun(re.Run)
		DeferCleanup(func() {
			stopRe()
			Expect(re.Close()).To(Succeed())
		})
		Eventually(func() []cesium.ChannelKey {
			stored := MustSucceed(re.Keys())
			keys := make([]cesium.ChannelKey, len(stored))
			for i, k := range stored {
				keys[i] = k.Key
			}
			return keys
		}).Should(Equal([]cesium.ChannelKey{breakIdx}))
		Eventually(fs.Exists).WithArguments(dir).Should(BeFalse())
	},
		Entry("when the log covers the Delete before Close", true),
		Entry("when the log does not cover the Delete before Close", false),
	)

	It("Should keep the data of a channel of the key that the next Open creates, when "+
		"the read ends after it", func(ctx SpecContext) {
		fs := xfs.NewMem()
		// The executor holds the work it gets after Close and runs it at the end, as a
		// busy executor may.
		var (
			closed atomic.Bool
			mu     sync.Mutex
			late   []func()
		)
		exec := func(f func()) {
			if closed.Load() {
				mu.Lock()
				late = append(late, f)
				mu.Unlock()
				return
			}
			go f()
		}
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithExecutor(exec),
		))
		stop := StartRun(db.Run)
		ch := cesium.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
			ch,
		)).To(Succeed())
		breakWrite(ctx, db, 10, 11, 12)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{breakData},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Eventually(func() int { return len(MustSucceed(db.Keys())) }).Should(Equal(1))
		stop()
		Expect(db.Close()).To(Succeed())
		closed.Store(true)
		Expect(iter.Close()).To(Succeed())
		re := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(log.MinFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stopRe := StartRun(re.Run)
		DeferCleanup(func() {
			stopRe()
			Expect(re.Close()).To(Succeed())
		})
		Expect(re.CreateChannel(ctx, ch)).To(Succeed())
		breakWrite(ctx, re, 30, 31, 32)
		mu.Lock()
		work := slices.Clone(late)
		mu.Unlock()
		for _, f := range work {
			f()
		}
		fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, breakData))
		Expect(fr.Get(breakData).Series).To(HaveLen(1))
		Expect(fr.Get(breakData).Series[0]).To(MatchSeriesDataV[int64](30, 31, 32))
	})
})
