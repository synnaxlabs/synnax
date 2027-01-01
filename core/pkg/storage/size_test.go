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
	"path"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// slowListFS is an xfs.FS that moves clock by took at each list of its root.
type slowListFS struct {
	xfs.FS
	clock *timetestutil.Clock
	took  *time.Duration
}

func (f slowListFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return slowListFS{FS: sub, clock: f.clock, took: f.took}, err
}

func (f slowListFS) List(name string) ([]xfs.FileInfo, error) {
	if name == "" && *f.took > 0 {
		f.clock.Advance(*f.took)
	}
	return f.FS.List(name)
}

var _ = Describe("Size of the telemetry", func() {
	var (
		clock  *timetestutil.Clock
		faulty *fstestutil.FaultyFS
		logs   *observer.ObservedLogs
		cfg    storage.LayerConfig
	)
	BeforeEach(func() {
		clock = timetestutil.NewClock(
			time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC),
		)
		faulty = fstestutil.WrapFaultyFS(xfs.NewMem())
		var core zapcore.Core
		core, logs = observer.New(zapcore.ErrorLevel)
		cfg = storage.LayerConfig{
			Instrumentation: alamos.New(
				"size",
				alamos.WithLogger(MustSucceed(alamos.NewLogger(
					alamos.LoggerConfig{ZapLogger: zap.New(core)},
				))),
			),
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        vfs.NewMem(),
			TSFS:        faulty,
			LogFileSize: LogFileSize,
			Clock:       clock,
			DiskReserve: new(telem.Size),
		}
	})
	// addFile adds a file with a name that the engine does not know, so it stays.
	addFile := func(name string, size int) {
		GinkgoHelper()
		dir := MustSucceed(faulty.Sub(path.Join("data", "cesium", "7")))
		Expect(xfs.WriteFile(dir, name, make([]byte, size))).To(Succeed())
	}
	// expectNext waits until the next measure is due in a minute.
	expectNext := func() {
		GinkgoHelper()
		Eventually(clock.Deadlines).
			Should(ContainElement(clock.Now().Add(time.Minute)))
	}

	It("Should measure the files at the start of Run, and then each minute", func(
		ctx SpecContext,
	) {
		l := MustOpenContext(storage.OpenLayer(ctx, cfg))
		_, ok := l.TSSize()
		Expect(ok).To(BeFalse())
		addFile("first", 1_000)
		StartRun(l.Run)
		expectNext()
		Expect(MustBeOK(l.TSSize())).To(Equal(telem.Size(1_000)))
		addFile("second", 500)
		clock.Advance(time.Minute - 1)
		Consistently(func() telem.Size { return MustBeOK(l.TSSize()) }).
			Should(Equal(telem.Size(1_000)))
		clock.Advance(1)
		expectNext()
		Expect(MustBeOK(l.TSSize())).To(Equal(telem.Size(1_500)))
	})

	Describe("How the disk is used", func() {
		type told struct {
			telemetry telem.Size
			disk      storage.DiskSpace
		}
		var (
			space  *spaceFS
			spaces chan told
		)
		BeforeEach(func() {
			space = &spaceFS{
				FS:    vfs.NewMem(),
				free:  5 * telem.Gigabyte,
				total: 40 * telem.Gigabyte,
			}
			spaces = make(chan told, 10)
			cfg.KVFS = space
			cfg.SpaceHandler = func(telemetry telem.Size, disk storage.DiskSpace) {
				spaces <- told{telemetry: telemetry, disk: disk}
			}
		})

		DescribeTable("Should tell it after each measure",
			func(ctx SpecContext, set, want *telem.Size) {
				cfg.DiskReserve = set
				l := MustOpenContext(storage.OpenLayer(ctx, cfg))
				addFile("first", 1_000)
				StartRun(l.Run)
				expectNext()
				disk := storage.DiskSpace{
					Size:    40 * telem.Gigabyte,
					Free:    5 * telem.Gigabyte,
					Reserve: *want,
				}
				Eventually(spaces).
					Should(Receive(Equal(told{telemetry: 1_000, disk: disk})))
				addFile("second", 500)
				disk.Free = 4 * telem.Gigabyte
				space.set(disk.Free, nil)
				Eventually(clock.Deadlines).
					Should(ContainElement(clock.Now().Add(time.Second)))
				clock.Advance(time.Second)
				Eventually(func() storage.DiskSpace { return MustBeOK(l.DiskSpace()) }).
					Should(Equal(disk))
				clock.Advance(time.Minute - time.Second)
				Eventually(spaces).
					Should(Receive(Equal(told{telemetry: 1_500, disk: disk})))
			},
			Entry("with the default reserve", nil, new(telem.Gigabyte)),
			Entry("with a reserve", new(2*telem.Gigabyte), new(2*telem.Gigabyte)),
			Entry("with no reserve", new(telem.Size), new(telem.Size)),
		)

		It("Should keep the size when it cannot read the disk", func(ctx SpecContext) {
			space.set(0, errors.New("the disk is gone"))
			l := MustOpenContext(storage.OpenLayer(ctx, cfg))
			addFile("first", 1_000)
			StartRun(l.Run)
			expectNext()
			Expect(MustBeOK(l.TSSize())).To(Equal(telem.Size(1_000)))
			Expect(spaces).ToNot(Receive())
		})

		It("Should tell nothing for a Layer in memory", func(ctx SpecContext) {
			l := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory:     new(true),
				Clock:        clock,
				SpaceHandler: cfg.SpaceHandler,
			}))
			StartRun(l.Run)
			expectNext()
			Expect(spaces).ToNot(Receive())
		})
	})

	It("Should wait 100 times as long as a slow measure took", func(ctx SpecContext) {
		took := new(time.Duration)
		cfg.TSFS = slowListFS{FS: faulty, clock: clock, took: took}
		l := MustOpenContext(storage.OpenLayer(ctx, cfg))
		start := clock.Now()
		*took = 2 * time.Second
		StartRun(l.Run)
		// The engine lists its root too, so a measure can take more than 2 seconds.
		Eventually(clock.Deadlines).Should(ContainElement(And(
			BeTemporally(">=", start.Add(200*time.Second)),
			BeTemporally("<", start.Add(time.Hour)),
		)))
	})

	It("Should keep the last size and log once per outage of the file lists", func(
		ctx SpecContext,
	) {
		l := MustOpenContext(storage.OpenLayer(ctx, cfg))
		addFile("first", 1_000)
		StartRun(l.Run)
		expectNext()
		addFile("second", 500)
		faulty.SetOptions(fstestutil.WithFailList())
		for range 2 {
			clock.Advance(time.Minute)
			expectNext()
			Expect(MustBeOK(l.TSSize())).To(Equal(telem.Size(1_000)))
		}
		const msg = "failed to measure the size of the telemetry"
		Expect(logs.FilterMessage(msg).Len()).To(Equal(1))
		faulty.SetOptions()
		clock.Advance(time.Minute)
		expectNext()
		Expect(MustBeOK(l.TSSize())).To(Equal(telem.Size(1_500)))
		faulty.SetOptions(fstestutil.WithFailList())
		clock.Advance(time.Minute)
		expectNext()
		Expect(logs.FilterMessage(msg).Len()).To(Equal(2))
	})
})
