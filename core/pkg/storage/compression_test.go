// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Compression of stored telemetry", func() {
	const (
		gb = telem.Gigabyte
		// n is the count of samples of 8 bytes that fill four blocks.
		n = 4 << 13
		// far is a time in seconds past the longest time that one file spans, so a
		// write there closes the file before it.
		far = 3_000_000
		// limit ends a spec whose files never get their turn. A slow disk stays far
		// below it.
		limit = SpecTimeout(time.Minute)
	)
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })
	// largest returns the size of the largest data file. An error means that a file
	// went away during the look.
	largest := func() (int64, error) {
		names, err := filepath.Glob(filepath.Join(dir, "cesium", "*", "*.seg"))
		if err != nil {
			return 0, err
		}
		var size int64
		for _, name := range names {
			info, err := os.Stat(name)
			if err != nil {
				return 0, err
			}
			size = max(size, info.Size())
		}
		return size, nil
	}

	DescribeTable("Should wait while a copy does not leave twice the reserve", func(
		ctx SpecContext,
		prepare func(ctx context.Context),
		old map[cesium.ChannelKey][]byte,
	) {
		prepare(ctx)
		disk := &spaceFS{FS: vfs.Default, free: 2*gb + 1, total: 1000 * gb}
		// The clock stands still until the second open, so after the reading of the
		// first, only the engine reads the space, once for each file that waits.
		clock := timetestutil.NewClock(time.Now())
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
			KVFS:        disk,
			Clock:       clock,
		}
		l, stop := MustSucceed2(openOnLog(ctx, cfg))
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
		}
		written := map[cesium.ChannelKey]telem.Series{
			indexCh.Key: telem.NewSeries(stamps),
			dataCh.Key:  telem.NewSeries(make([]float64, n)),
		}
		writeSeries(ctx, l, 10, written)
		before := disk.readings()
		write(ctx, l, far, indexCh.Key, dataCh.Key)
		Eventually(ctx, disk.readings).
			Should(BeNumerically(">=", before+2), "a file did not wait for space")
		Expect(stop()).To(Succeed())
		Expect(largest()).To(BeNumerically(">=", 8*n), "no file stayed raw")

		disk.set(3*gb, nil)
		l, stop = MustSucceed2(openOnLog(ctx, cfg))
		Eventually(ctx, func() (int64, error) {
			// The engine spreads its copies over time on this clock.
			clock.Advance(time.Second)
			return largest()
		}).Should(BeNumerically("<", 8*n/2), "a file with space was not compressed")
		want := make(map[cesium.ChannelKey][]byte)
		for key, s := range written {
			want[key] = slices.Concat(old[key], s.Data, samples(far, key).Data)
		}
		Expect(samplesOf(ctx, l)).To(Equal(want))
		Expect(stop()).To(Succeed())
	},
		Entry("with no backup", func(context.Context) {}, nil, limit),
		Entry("with a backup from before 0.63", func(ctx context.Context) {
			createOld(ctx, dir, "0.62.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			_, stop := MustSucceed2(openOnLog(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: LogFileSize,
			}))
			Expect(stop()).To(Succeed())
			onlyBackup(dir)
		}, oldSamples(1), limit),
	)
})
