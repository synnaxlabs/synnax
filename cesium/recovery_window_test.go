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
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recovery reads of the pointer log", func() {
	types := testutil.Types(
		testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
	)
	open := func(ctx context.Context, fs xfs.FS, size telem.Size) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(size),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	}
	// largestAt opens the database and returns it with the size of the largest read of
	// a
	// log at that open.
	largestAt := func(
		ctx context.Context,
		fs xfs.FS,
		size telem.Size,
	) (*cesium.DB, int64) {
		GinkgoHelper()
		var (
			mu      sync.Mutex
			largest int
		)
		disk := Intercept(fs)
		reads := disk.Add(func(c *Call) bool {
			return c.Op == OpReadAt && strings.HasSuffix(c.Path, ".log")
		}, func(c *Call, next func() error) error {
			err := next()
			mu.Lock()
			defer mu.Unlock()
			largest = max(largest, len(c.Data))
			return err
		})
		db := MustSucceed(open(ctx, disk, size))
		reads.Stop()
		mu.Lock()
		defer mu.Unlock()
		return db, int64(largest)
	}

	DescribeTable(
		"Should read a log in reads much smaller than the log at open",
		func(ctx SpecContext, size telem.Size) {
			fs := xfs.NewMem()
			stamps := []telem.TimeStamp{1 * telem.SecondTS, 2 * telem.SecondTS}
			for _, stamp := range stamps {
				db := MustSucceed(open(ctx, fs, size))
				stop := StartRun(db.Run)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{
						1,
					},
					Start: stamp,
					Clock: 1,
					Types: types,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{1},
					[]telem.Series{telem.NewSeriesV(stamp)},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}
			db, largest := largestAt(ctx, fs, size)
			stop := StartRun(db.Run)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fr.Get(1).Series).To(HaveExactElements(
				MatchSeriesData(telem.NewSeriesV(stamps[0])),
				MatchSeriesData(telem.NewSeriesV(stamps[1])),
			))
			Expect(largest).To(BeNumerically(">", 0))
			Expect(largest).To(BeNumerically("<=", 1<<20))
		},
		Entry("a log of 8 MiB", telem.Size(minLogFileSize)),
		Entry("a log of 32 MiB", telem.Size(4*minLogFileSize)),
	)

	It("Should read the logs in reads much smaller than a log at open after the log "+
		"switches", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := MustSucceed(open(ctx, fs, minLogFileSize))
		stop := StartRun(db.Run)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1}, Start: telem.SecondTS, Clock: 1,
			Types: types,
		}))
		// Each commit syncs a frame of one block, so 1,000 commits pass three quarters
		// of the log and switch it.
		const commits = 1_000
		for i := range commits {
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{1},
				[]telem.Series{telem.NewSeriesV(telem.TimeStamp(i+1) * telem.SecondTS)},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(func() (bool, error) { return fs.Exists(log.Name(2)) }).
			Should(BeTrue())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db, largest := largestAt(ctx, fs, minLogFileSize)
		stop = StartRun(db.Run)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fr.Get(1).Len()).To(Equal(int64(commits)))
		Expect(largest).To(BeNumerically(">", 0))
		Expect(largest).To(BeNumerically("<=", 1<<20))
	})
})
