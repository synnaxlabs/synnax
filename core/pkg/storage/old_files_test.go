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
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Old time-series files", func() {
	const (
		gb = telem.Gigabyte
		// checkFailed is the message of a failed check for a backup that needs them.
		checkFailed = "failed to check whether a backup needs the old time-series " +
			"files, so they stay until the next start"
		// unnamed is the message of the engine about an old file that no record names.
		// It logs one only while it may replace old files.
		unnamed = "an old data file that no record names stays on the disk"
		unread  = "cannot read the free space of the disk, so stored telemetry waits " +
			"for its compression"
		// limit ends a spec that hangs before CI ends the job with no report. A slow
		// disk stays far below it.
		limit = SpecTimeout(5 * time.Minute)
	)
	var (
		dir   string
		clock *timetestutil.Clock
	)
	BeforeEach(func(ctx SpecContext) {
		dir = GinkgoT().TempDir()
		clock = timetestutil.NewClock(time.Now())
		createOld(ctx, dir, "0.62.0")
		writeOld(dir, 1, indexCh.Key, dataCh.Key)
	})
	files := func(pattern string) func() ([]string, error) {
		return func() ([]string, error) {
			return filepath.Glob(filepath.Join(dir, "cesium", "*", pattern))
		}
	}
	olds := files("[0-9]*.domain")
	// paced returns list, and moves the clock before each call of it. The engine limits
	// the files that its background work makes on that clock.
	paced := func(list func() ([]string, error)) func() ([]string, error) {
		return func() ([]string, error) {
			clock.Advance(time.Second)
			return list()
		}
	}
	// start opens dir with cfgs and runs the layer until the returned stop. The layer
	// goes by clock unless cfgs set another, and only paced moves clock.
	start := func(
		ctx context.Context,
		cfgs ...storage.LayerConfig,
	) (l *storage.Layer, stop func()) {
		GinkgoHelper()
		l = MustSucceed(storage.OpenLayer(ctx, append([]storage.LayerConfig{{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
			Clock:       clock,
		}}, cfgs...)...))
		if l.Update != nil {
			Expect(l.Update.Commit()).To(Succeed())
		}
		stopRun := StartRun(l.Run)
		return l, func() {
			GinkgoHelper()
			stopRun()
			Expect(l.Close(ctx)).To(Succeed())
		}
	}
	// convert updates dir from 0.62.0 to 0.63.0, which backs up the old layout, and
	// lets the engine check each old file.
	convert := func(ctx context.Context) {
		GinkgoHelper()
		_, stop := start(ctx)
		Eventually(ctx, paced(files("*.chk"))).Should(HaveLen(2))
		stop()
		Expect(olds()).To(HaveLen(2))
	}
	dropBackup := func() {
		GinkgoHelper()
		Expect(os.Remove(archiveFile(dir, onlyBackup(dir)))).To(Succeed())
	}

	DescribeTable("Should replace them once no backup needs them", func(
		ctx SpecContext,
		prepare func(ctx context.Context),
		cfg storage.LayerConfig,
	) {
		prepare(ctx)
		l, stop := start(ctx, cfg)
		Eventually(ctx, paced(olds)).Should(BeEmpty())
		Expect(samplesOf(ctx, l)).To(Equal(oldSamples(1)))
		stop()
		l, stop = start(ctx, cfg)
		Expect(samplesOf(ctx, l)).To(Equal(oldSamples(1)))
		stop()
	},
		Entry("with no backup left", func(ctx context.Context) {
			convert(ctx)
			dropBackup()
		}, storage.LayerConfig{}, limit),
		Entry("with only a backup of the new layout", func(ctx context.Context) {
			convert(ctx)
			dropBackup()
			_, stop := start(ctx, storage.LayerConfig{
				Version:     "0.64.0",
				DiskReserve: new(telem.Size(1 << 62)),
			})
			stop()
			onlyBackup(dir)
		}, storage.LayerConfig{Version: "0.64.0"}, limit),
		Entry("in the update itself with backups off", func(context.Context) {},
			storage.LayerConfig{UpdateBackupDisabled: new(true)}, limit),
	)

	DescribeTable("Should keep them while going back can need them", func(
		ctx SpecContext,
		prepare func(ctx context.Context),
		cfg storage.LayerConfig,
		logged int,
	) {
		prepare(ctx)
		stray := filepath.Join(dir, "cesium", "1", "9.domain")
		writeFile(stray, "stray")
		// The engine removes the file after it goes through the directory of key 1.
		last := filepath.Join(dir, "cesium", "2", "00000000000fffff.seg")
		writeFile(last, "")
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		cfg.Instrumentation = ins
		// A copy waits on the clock, so only a clock that goes on shows a wrong copy.
		cfg.Clock = xtime.Real
		_, stop := start(ctx, cfg)
		Eventually(ctx, last).ShouldNot(BeAnExistingFile())
		stop()
		Expect(logs.FilterMessage(unnamed).Len()).To(BeZero())
		Expect(logs.FilterMessage(checkFailed).Len()).To(Equal(logged))
		Expect(olds()).To(HaveLen(3))
	},
		Entry("with a backup of the old layout", convert,
			storage.LayerConfig{}, 0, limit),
		Entry("with a newer backup beside it", func(ctx context.Context) {
			convert(ctx)
			_, stop := start(ctx, storage.LayerConfig{Version: "0.64.0"})
			stop()
			Expect(newBackups(dir).List()).To(HaveLen(2))
		}, storage.LayerConfig{Version: "0.64.0"}, 0, limit),
		Entry("with a backup that does not read", func(ctx context.Context) {
			convert(ctx)
			writeFile(archiveFile(dir, onlyBackup(dir)), "not an archive")
		}, storage.LayerConfig{}, 1, limit),
		Entry("with data that a dev Core converted", func(ctx context.Context) {
			_, stop := start(ctx, storage.LayerConfig{Version: "0.0.0"})
			stop()
		}, storage.LayerConfig{Version: "0.0.0"}, 0, limit),
	)

	DescribeTable("Should copy a file that frees nothing only while the copy leaves "+
		"twice the reserve", func(
		ctx SpecContext,
		free telem.Size,
		readErr error,
		unreadLogs types.GomegaMatcher,
	) {
		convert(ctx)
		dropBackup()
		disk := &spaceFS{FS: vfs.Default, free: free, total: 1000 * gb, err: readErr}
		// The clock stands still, so after the reading of the open, only the engine
		// reads the space, once in a pass with no room.
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		l, stop := start(ctx, storage.LayerConfig{
			Instrumentation: ins,
			KVFS:            disk,
		})
		Eventually(ctx, disk.readings).Should(BeNumerically(">=", 2))
		// A delete starts another pass. Its reading comes after the end of each copy of
		// the pass before.
		before := disk.readings()
		Expect(l.TS.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{dataCh.Key},
			nil,
			telem.SecondTS.Range(2*telem.SecondTS),
		)).To(Succeed())
		Eventually(ctx, disk.readings).Should(BeNumerically(">", before))
		stop()
		Expect(olds()).To(HaveLen(2))
		Expect(files("*.seg")()).To(BeEmpty())
		Expect(logs.FilterMessage(unread).All()).To(unreadLogs)

		disk.set(3*gb, nil)
		_, stop = start(ctx, storage.LayerConfig{KVFS: disk})
		Eventually(ctx, paced(olds)).Should(BeEmpty())
		stop()
	},
		Entry("with twice the reserve and a byte", 2*gb+1, nil, BeEmpty(), limit),
		Entry("with less than the reserve", gb/2, nil, BeEmpty(), limit),
		Entry(
			"with a failed reading",
			500*gb,
			errors.New("no reading"),
			Not(BeEmpty()),
			limit,
		),
	)
})
