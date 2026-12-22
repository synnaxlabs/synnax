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
	"fmt"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Log delete reserve", func() {
	var fs xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
	})
	BeforeEach(func() { fs = xfs.NewMem() })
	open := func(ctx SpecContext, opts ...cesium.Option) (*cesium.DB, error) {
		return cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
		}, opts...)...)
	}

	It("Should keep a delete reserve of 1 MiB by default, so the smallest log is 8 "+
		"MiB", func(ctx SpecContext) {
		const size = 8<<20 - log.BlockSize
		Expect(open(ctx, cesium.WithLogFileSize(size))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"log file size %d is not a whole number of 4096-byte blocks of at "+
					"least 8388608 bytes",
				size,
			))),
		))
	})

	DescribeTable("Should refuse a delete reserve that is not whole 4 KiB blocks from "+
		"64 KiB to 1 GiB", func(ctx SpecContext, reserve telem.Size) {
		Expect(open(
			ctx,
			cesium.WithLogFileSize(8<<20),
			cesium.WithLogDeleteReserve(reserve),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"log delete reserve %d is not a whole number of 4096-byte blocks "+
					"from 65536 to 1073741824 bytes",
				reserve,
			))),
		))
		Expect(fs.List("")).To(BeEmpty())
	},
		Entry("negative", telem.Size(-log.BlockSize)),
		Entry("under 64 KiB", telem.Size(64<<10-log.BlockSize)),
		Entry("not whole blocks", telem.Size(64<<10+1)),
		Entry("over 1 GiB", telem.Size(1<<30+log.BlockSize)),
		Entry("so large that 8 times it overflows", telem.Size(1<<60)),
	)

	It("Should refuse a log file under 8 times a delete reserve that is set",
		func(ctx SpecContext) {
			const size = 512<<10 - log.BlockSize
			Expect(open(
				ctx,
				cesium.WithLogFileSize(size),
				cesium.WithLogDeleteReserve(64<<10),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(fmt.Sprintf(
					"log file size %d is not a whole number of 4096-byte blocks of at "+
						"least 524288 bytes",
					size,
				))),
			))
		})

	It("Should make each log file 8 times a delete reserve that is set",
		func(ctx SpecContext) {
			db := MustSucceed(open(
				ctx,
				cesium.WithLogFileSize(512<<10),
				cesium.WithLogDeleteReserve(64<<10),
			))
			StartRun(db.Run)()
			Expect(db.Close(ctx)).To(Succeed())
			var logs int
			for _, info := range MustSucceed(fs.List("")) {
				if strings.HasSuffix(info.Name(), ".log") {
					logs++
					Expect(info.Size()).To(Equal(int64(512<<10)), info.Name())
				}
			}
			Expect(logs).To(BeNumerically(">=", 1))
		})

	It("Should fire SyncDue of a writer once its records pass 4 times a delete "+
		"reserve that is set", func(ctx SpecContext) {
		largest := &atomic.Int64{}
		fs = largestLogWriteFS{FS: fs, largest: largest}
		db := MustSucceed(open(
			ctx,
			cesium.WithLogFileSize(512<<10),
			cesium.WithLogDeleteReserve(64<<10),
		))
		stop := StartRun(db.Run)
		const clock cesium.ChannelKey = 1
		keys := []cesium.ChannelKey{clock}
		channels := []testutil.Channel{
			{Key: clock, IsIndex: true, DataType: telem.TimestampT},
		}
		for key := cesium.ChannelKey(2); key <= 100; key++ {
			keys = append(keys, key)
			channels = append(channels, testutil.Channel{
				Key:      key,
				Index:    clock,
				DataType: telem.Int64T,
			})
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    testutil.Types(channels...),
			Clock:    clock,
			Start:    telem.SecondTS,
		}))
		limit := log.EntryLimitAt(64 << 10)
		for second := telem.TimeStamp(1); largest.Load() <= limit; second++ {
			Expect(second).To(BeNumerically("<", 4000), "no sync")
			series := make([]telem.Series, len(keys))
			series[0] = telem.NewSeriesSecondsTSV(second)
			for i := range keys[1:] {
				series[i+1] = telem.NewSeriesV(int64(second))
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
			select {
			case <-w.SyncDue():
				Expect(w.Sync(ctx)).To(Succeed())
			default:
			}
		}
		Expect(largest.Load()).To(
			BeNumerically("<", log.EntryLimitAt(log.DeleteReserve)),
		)
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	})
})

// largestLogWriteFS keeps in largest the length of the largest write of frames to a log
// file.
type largestLogWriteFS struct {
	xfs.FS
	largest *atomic.Int64
}

func (f largestLogWriteFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return sub, err
	}
	return largestLogWriteFS{FS: sub, largest: f.largest}, nil
}

func (f largestLogWriteFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return largestLogWrite{File: file, largest: f.largest}, nil
}

type largestLogWrite struct {
	xfs.File
	largest *atomic.Int64
}

func (f largestLogWrite) WriteAt(p []byte, off int64) (int, error) {
	for n := int64(len(p)); off >= log.FramesStart; {
		last := f.largest.Load()
		if n <= last || f.largest.CompareAndSwap(last, n) {
			break
		}
	}
	return f.File.WriteAt(p, off)
}
