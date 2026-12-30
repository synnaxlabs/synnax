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
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Sync of a writer with many groups", func() {
	// More groups than one Sync syncs at once.
	const groups = 20
	var (
		disk  *fault.FS
		calls *testutil.Interceptor
		db    *cesium.DB
		w     *cesium.Writer
		data  []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		calls = testutil.Intercept(disk)
		db = mustOpenDBOnFS(ctx, calls, cesium.WithClockKeys((&clockLease{}).take))
		db.SetRecordedClocks(nil)
		data = make([]cesium.ChannelKey, groups)
		cfg := cesium.WriterConfig{
			Start: telem.SecondTS,
			Types: make(map[cesium.ChannelKey]telem.DataType, groups),
		}
		for i := range data {
			data[i] = GenerateChannelKey()
			cfg.Types[data[i]] = telem.Int64T
			cfg.Groups = append(cfg.Groups, cesium.Group{Keys: data[i : i+1]})
		}
		w = MustSucceed(db.OpenWriter(ctx, cfg))
	})
	// commit writes and commits a sample of value in each group.
	commit := func(ctx SpecContext, value int64) {
		GinkgoHelper()
		clocks := w.Clocks()
		series := make([]telem.Series, 0, 2*groups)
		for range clocks {
			series = append(
				series,
				telem.NewSeriesSecondsTSV(telem.TimeStamp(value)),
			)
		}
		for range data {
			series = append(series, telem.NewSeriesV(value))
		}
		mustWrite(ctx, w, telem.MultiFrame(append(clocks, data...), series))
		mustCommit(ctx, w)
	}
	stored := func(
		ctx SpecContext,
		db *cesium.DB,
		key cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
		values := make([]int64, 0, len(series))
		for _, s := range series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	It("Should make a group durable while the sync of another waits", func(
		ctx SpecContext,
	) {
		commit(ctx, 1)
		hold := calls.Hold(syncsIn(data[0]))
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.Held).Should(BeClosed())
		Eventually(func(g Gomega) {
			crashed := openDBOnFS(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
			defer func() { g.Expect(crashed.Close(ctx)).To(Succeed()) }()
			for _, key := range data[1:] {
				g.Expect(stored(ctx, crashed, key)).To(Equal([]int64{1}))
			}
		}).Should(Succeed())
		Consistently(synced).ShouldNot(Receive())
		hold.Release()
		Eventually(synced).Should(Receive(Succeed()))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should lose no sample of an earlier Sync over a crash at any sync of a file",
		func(ctx SpecContext) {
			commit(ctx, 1)
			Expect(w.Sync(ctx)).To(Succeed())
			commit(ctx, 2)
			var (
				mu     sync.Mutex
				images []*fault.FS
			)
			image := func() {
				GinkgoHelper()
				defer GinkgoRecover()
				mu.Lock()
				defer mu.Unlock()
				images = append(images, MustSucceed(disk.Crash(fault.CrashConfig{})))
			}
			rule := calls.After(testutil.On(testutil.OpSync), image)
			Expect(w.Sync(ctx)).To(Succeed())
			rule.Stop()
			image()
			Expect(w.Close(ctx)).To(Succeed())
			// The idle mark of the log can still add an image after rule.Stop.
			mu.Lock()
			taken := slices.Clone(images)
			mu.Unlock()
			// Each group syncs two files.
			Expect(len(taken)).To(BeNumerically(">", 2*groups))
			for i, image := range taken {
				crashed := openDBOnFS(ctx, image)
				for _, key := range data {
					match := Equal([]int64{1, 2})
					if i < len(taken)-1 {
						match = Or(match, Equal([]int64{1}))
					}
					Expect(stored(ctx, crashed, key)).To(match, "crash %d", i)
				}
				Expect(crashed.Close(ctx)).To(Succeed())
			}
		},
	)

	It("Should return the error of each group that fails, and make the others durable",
		func(ctx SpecContext) {
			commit(ctx, 1)
			Expect(w.Sync(ctx)).To(Succeed())
			commit(ctx, 2)
			failed := map[int]error{
				0:          errors.New("the first group failed"),
				groups - 1: errors.New("the last group failed"),
			}
			fails := make([]OmegaMatcher, 0, len(failed))
			for i, err := range failed {
				calls.Add(
					syncsIn(data[i]),
					func(*testutil.Call, func() error) error { return err },
				)
				fails = append(fails, MatchError(err))
			}
			Expect(w.Sync(ctx)).To(And(fails...))
			crashed := mustOpenDBOnFS(
				ctx,
				MustSucceed(disk.Crash(fault.CrashConfig{})),
			)
			for i, key := range data {
				want := []int64{1, 2}
				if failed[i] != nil {
					want = want[:1]
				}
				Expect(stored(ctx, crashed, key)).To(Equal(want), "group %d", i)
				Expect(stored(ctx, db, key)).To(Equal(want), "group %d", i)
			}
			Expect(w.Close(ctx)).To(And(fails...))
		},
	)

	It("Should report the loss of a failed takeover when a Close ends it early", func(
		ctx SpecContext,
	) {
		commit(ctx, 1)
		// The first groups hold every place of the Sync, so it does not reach the last.
		last := data[groups-1]
		hold := calls.Hold(func(c *testutil.Call) bool {
			return !syncsIn(last)(c) && slices.ContainsFunc(
				data,
				func(key cesium.ChannelKey) bool { return syncsIn(key)(c) },
			)
		})
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.Held).Should(BeClosed())
		errDisk := errors.New("the last group failed")
		calls.Add(
			syncsIn(last),
			func(*testutil.Call, func() error) error { return errDisk },
		)
		next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:      2 * telem.SecondTS,
			Types:      map[cesium.ChannelKey]telem.DataType{last: telem.Int64T},
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{last}}},
			Inheriting: true,
		}))
		Expect(db.Takeover(ctx, w, next, last)).To(SatisfyAll(
			MatchError(errDisk),
			beMarked(cesium.ErrTakeoverRefused),
		))
		Expect(stored(ctx, db, last)).To(BeEmpty())
		closed := make(chan error, 1)
		go func() { closed <- w.Close(ctx) }()
		// Only while a Close runs does a broken writer let SyncClock pass.
		Eventually(func() error {
			return w.SyncClock(ctx, GenerateChannelKey())
		}).Should(Succeed())
		hold.Release()
		Eventually(synced).Should(Receive(MatchError(errDisk)))
		Eventually(closed).Should(Receive(MatchError(errDisk)))
		Expect(next.Close(ctx)).To(Succeed())
	})
})
