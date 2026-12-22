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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recovery reads of the pointer log", func() {
	open := func(ctx context.Context, fs xfs.FS, size telem.Size) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(size),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	}
	DescribeTable(
		"Should read a log in reads much smaller than the log at open",
		func(ctx SpecContext, size telem.Size) {
			fs := xfs.NewMem()
			stamps := []telem.TimeStamp{1 * telem.SecondTS, 2 * telem.SecondTS}
			for i, stamp := range stamps {
				db := MustSucceed(open(ctx, fs, size))
				stop := StartRun(db.Run)
				if i == 0 {
					Expect(db.CreateChannel(ctx, cesium.Channel{
						Key: 1, IsIndex: true, DataType: telem.TimestampT,
					})).To(Succeed())
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{1}, Start: stamp, Clock: 1,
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
			largest := &atomic.Int64{}
			db := MustSucceed(open(ctx, largestReadFS{FS: fs, largest: largest}, size))
			opened := largest.Load()
			stop := StartRun(db.Run)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(fr.Get(1).Series).To(HaveExactElements(
				MatchSeriesData(telem.NewSeriesV(stamps[0])),
				MatchSeriesData(telem.NewSeriesV(stamps[1])),
			))
			Expect(opened).To(BeNumerically(">", 0))
			Expect(opened).To(BeNumerically("<=", 1<<20))
		},
		Entry("a log of 8 MiB", telem.Size(minLogFileSize)),
		Entry("a log of 32 MiB", telem.Size(4*minLogFileSize)),
	)

	It("Should read the logs in reads much smaller than a log at open after the log "+
		"switches", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := MustSucceed(open(ctx, fs, minLogFileSize))
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1}, Start: telem.SecondTS, Clock: 1,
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
		largest := &atomic.Int64{}
		db = MustSucceed(
			open(ctx, largestReadFS{FS: fs, largest: largest}, minLogFileSize),
		)
		opened := largest.Load()
		stop = StartRun(db.Run)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fr.Get(1).Len()).To(Equal(int64(commits)))
		Expect(opened).To(BeNumerically(">", 0))
		Expect(opened).To(BeNumerically("<=", 1<<20))
	})
})

// largestReadFS records the largest single read of a log file in largest.
type largestReadFS struct {
	xfs.FS
	largest *atomic.Int64
}

func (f largestReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	f.FS = sub
	return f, nil
}

func (f largestReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return largestReadFile{File: file, largest: f.largest}, nil
}

type largestReadFile struct {
	xfs.File
	largest *atomic.Int64
}

func (f largestReadFile) ReadAt(p []byte, off int64) (int, error) {
	for n := int64(len(p)); ; {
		at := f.largest.Load()
		if n <= at || f.largest.CompareAndSwap(at, n) {
			break
		}
	}
	return f.File.ReadAt(p, off)
}
