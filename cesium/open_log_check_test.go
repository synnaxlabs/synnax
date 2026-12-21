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
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openLog opens and runs Cesium on the pointer log in fs, with the smallest log and
// opts, and returns its close. The smallest log keeps each crash image small: an open
// writes its whole log file as zeros.
func openLog(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (*cesium.DB, func() error, error) {
	db, err := cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs), heldIdentity(fs),
		cesium.WithPointerLog(),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithRandom(rand.NewPCG(1, 2)),
		cesium.WithLogFileSize(minLogFileSize),
	}, opts...)...)
	if err != nil {
		return nil, nil, err
	}
	stop := GoRun(ctx, db.Run)
	return db, func() error {
		if err := stop(); err != nil {
			return err
		}
		return db.Close(ctx)
	}, nil
}

// durableFS calls onEvent after each call that changes what a crash keeps: a create, a
// truncate, a sync, a remove, a rename, and a directory sync. It calls onWrite, when
// set, after each write.
type durableFS struct {
	xfs.FS
	onEvent func()
	onWrite func()
}

func (f durableFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		f.onEvent()
	}
	return durableFile{File: file, onEvent: f.onEvent, onWrite: f.onWrite}, nil
}

func (f durableFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.onEvent()
	return durableFS{FS: sub, onEvent: f.onEvent, onWrite: f.onWrite}, nil
}

func (f durableFS) Remove(name string) error {
	defer f.onEvent()
	return f.FS.Remove(name)
}

func (f durableFS) Rename(from, to string) error {
	defer f.onEvent()
	return f.FS.Rename(from, to)
}

func (f durableFS) SyncDir(name string) error {
	defer f.onEvent()
	return f.FS.SyncDir(name)
}

type durableFile struct {
	xfs.File
	onEvent func()
	onWrite func()
}

func (f durableFile) WriteAt(p []byte, off int64) (int, error) {
	if f.onWrite != nil {
		defer f.onWrite()
	}
	return f.File.WriteAt(p, off)
}

func (f durableFile) Truncate(size int64) error {
	defer f.onEvent()
	return f.File.Truncate(size)
}

func (f durableFile) Sync() error {
	defer f.onEvent()
	return f.File.Sync()
}

// images hands a crash image of disk to its checker at each call of take while taking
// holds. The checker opens and closes each image on the ctx of check. The channel holds
// none, so a take waits while the checker has an image. The owners of a DB take them
// from their own goroutines, so one lock orders the takes.
type images struct {
	disk   *fault.FS
	runKey uint64
	images chan *fault.FS
	// mu guards taking, taken, and the close of images.
	mu     sync.Mutex
	taking bool
	taken  int
}

// check starts the checker of im on ctx and starts the takes. stop, which a cleanup of
// the spec also calls, ends the takes, waits for the checker, and returns the number of
// images and a line for each image that did not open and close.
func (im *images) check(ctx context.Context) (stop func() (int, []string)) {
	im.mu.Lock()
	im.images = make(chan *fault.FS)
	im.taking = true
	im.mu.Unlock()
	var (
		checker sync.WaitGroup
		checked int
		failed  []string
	)
	checker.Go(func() {
		for image := range im.images {
			_, closeImage, err := openLog(ctx, image)
			if err == nil {
				err = closeImage()
			}
			if err != nil {
				failed = append(
					failed,
					fmt.Sprintf("run key %d, image %d: %v", im.runKey, checked, err),
				)
			}
			checked++
		}
	})
	stop = sync.OnceValues(func() (int, []string) {
		im.mu.Lock()
		im.taking = false
		close(im.images)
		im.mu.Unlock()
		checker.Wait()
		return checked, failed
	})
	DeferCleanup(func() { stop() })
	return stop
}

func (im *images) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if !im.taking {
		return
	}
	im.images <- MustSucceed(im.disk.Crash(fault.CrashConfig{
		RunKey:            im.runKey*1_000 + uint64(im.taken),
		EntrySurvivalRate: 0.5,
		DataSurvivalRate:  0.5,
	}))
	im.taken++
}

// plainChannel prints each field of a channel, which the String of cesium.Channel does
// not.
type plainChannel cesium.Channel

var _ = Describe("Pointer log open check", func() {
	It("Should open each crash image of the first open of a database", func(
		ctx SpecContext,
	) {
		failures := make([]string, 0, 4)
		for runKey := range uint64(4) {
			im := &images{
				disk:   MustSucceed(fault.New(fault.Config{})),
				runKey: runKey,
			}
			stop := im.check(ctx)
			_, closeDB := MustSucceed2(
				openLog(ctx, durableFS{FS: im.disk, onEvent: im.take}),
			)
			Expect(closeDB()).To(Succeed())
			taken, failed := stop()
			Expect(taken).To(BeNumerically(">", 0))
			failures = append(failures, failed...)
		}
		Expect(failures).To(BeEmpty())
	})

	It("Should open each crash image of a channel create", func(ctx SpecContext) {
		failures := make([]string, 0, 4)
		for runKey := range uint64(4) {
			im := &images{
				disk:   MustSucceed(fault.New(fault.Config{})),
				runKey: runKey,
			}
			db, closeDB := MustSucceed2(openLog(ctx, durableFS{
				FS:      im.disk,
				onEvent: im.take,
				onWrite: im.take,
			}))
			stop := im.check(ctx)
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: 1, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			taken, failed := stop()
			Expect(closeDB()).To(Succeed())
			Expect(taken).To(BeNumerically(">", 0))
			failures = append(failures, failed...)
		}
		Expect(failures).To(BeEmpty())
	})

	It("Should open with the channel that it created after one bad read of each "+
		"block", func(ctx SpecContext) {
		ch := cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		}
		disk := MustSucceed(fault.New(fault.Config{}))
		db, closeDB := MustSucceed2(openLog(ctx, disk))
		Expect(db.CreateChannel(ctx, ch)).To(Succeed())
		ch = MustSucceed(db.RetrieveChannel(ctx, 1))
		Expect(closeDB()).To(Succeed())
		syncAll(disk, "")
		var failures []string
		for runKey := range uint64(8) {
			// The first read of each block of the image flips one bit. A second read is
			// good.
			image := MustSucceed(disk.Crash(fault.CrashConfig{
				Image: fault.Config{RunKey: runKey, ReadCorruptionRate: 1},
			}))
			db, closeImage, err := openLog(ctx, image)
			if err != nil {
				failures = append(failures, fmt.Sprintf("run key %d: %v", runKey, err))
				continue
			}
			got, err := db.RetrieveChannel(ctx, 1)
			if err != nil || got != ch {
				failures = append(failures, fmt.Sprintf(
					"run key %d: %+v: %v", runKey, plainChannel(got), err,
				))
			}
			Expect(closeImage()).To(Succeed())
		}
		Expect(failures).To(BeEmpty())
	})

	It("Should put the Restart in log 1 when a crash past three quarters of it finds "+
		"no room for log 2", func(ctx SpecContext) {
		const size = minLogFileSize
		small := cesium.WithLogFileSize(telem.Size(size))
		disk := MustSucceed(fault.New(fault.Config{}))
		end := &atomic.Int64{}
		db, closeDB := MustSucceed2(
			openLog(ctx, noNextLogFS{FS: disk, end: end}, small),
		)
		// The open fills log 1 with zeros.
		end.Store(0)
		Expect(
			fillLog(ctx, db, 1, endsPast(end, size/4*3+32*log.BlockSize)),
		).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{
			Image: fault.Config{Capacity: size + 1<<20},
		}))
		Expect(closeDB()).To(Succeed())
		_, closeImage := MustSucceed2(openLog(ctx, image, small))
		Expect(closeImage()).To(Succeed())
	})

	It("Should create a channel on a disk with room for it but not for the next log",
		func(ctx SpecContext) {
			disk := MustSucceed(
				fault.New(fault.Config{Capacity: minLogFileSize + 1<<20}),
			)
			db, closeDB := MustSucceed2(openLog(ctx, disk))
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: 1, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(closeDB()).To(Succeed())
			Expect(disk.Stat(log.Name(2))).Error().To(MatchError(os.ErrNotExist))
		},
	)

	It("MAINPROOF Should open with the stamp that it wrote after one bad read of each "+
		"block", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db, closeDB := MustSucceed2(openLog(ctx, disk))
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1},
			Clock:    1,
			Start:    10 * telem.SecondTS,
		}))
		fr0 := telem.UnaryFrame(cesium.ChannelKey(1), telem.NewSeriesSecondsTSV(10))
		MustSucceed2(w.Write(ctx, fr0, nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(closeDB()).To(Succeed())
		syncAll(disk, "")
		var failures []string
		for runKey := range uint64(8) {
			image := MustSucceed(disk.Crash(fault.CrashConfig{
				Image: fault.Config{RunKey: runKey, ReadCorruptionRate: 1},
			}))
			db, closeImage, err := openLog(ctx, image)
			if err != nil {
				failures = append(failures, fmt.Sprintf("run key %d: %v", runKey, err))
				continue
			}
			fr, err := db.Read(ctx, telem.TimeRangeMax, 1)
			var got []telem.TimeStamp
			for _, s := range fr.Get(1).Series {
				got = append(got, s.Unmarshal[telem.TimeStamp]()...)
			}
			if err != nil || len(got) != 1 || got[0] != 10*telem.SecondTS {
				failures = append(failures, fmt.Sprintf(
					"run key %d: %v: %v", runKey, got, err,
				))
			}
			Expect(closeImage()).To(Succeed())
		}
		Expect(failures).To(BeEmpty())
	})
})

var _ = Describe("CHECKEDPROOF", func() {
	DescribeTable("CHECKEDPROOF a stamp read after one bad read of each block", func(
		ctx SpecContext,
		opts ...cesium.Option,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := openDBOnFS(ctx, disk, opts...)
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: 1, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{1},
			Clock:    1,
			Start:    10 * telem.SecondTS,
		}))
		fr0 := telem.UnaryFrame(cesium.ChannelKey(1), telem.NewSeriesSecondsTSV(10))
		MustSucceed2(w.Write(ctx, fr0, nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		syncAll(disk, "")
		var wrong []string
		for runKey := range uint64(8) {
			image := MustSucceed(disk.Crash(fault.CrashConfig{
				Image: fault.Config{RunKey: runKey, ReadCorruptionRate: 1},
			}))
			re := openDBOnFS(ctx, image, opts...)
			stopRe := StartRun(re.Run)
			fr, err := re.Read(ctx, telem.TimeRangeMax, 1)
			var got []telem.TimeStamp
			for _, s := range fr.Get(1).Series {
				got = append(got, s.Unmarshal[telem.TimeStamp]()...)
			}
			fmt.Printf("CHECKEDPROOF run key %d: %v: %v\n", runKey, got, err)
			if err == nil && (len(got) != 1 || got[0] != 10*telem.SecondTS) {
				wrong = append(wrong, fmt.Sprintf("run key %d: %v", runKey, got))
			}
			stopRe()
			Expect(re.Close(ctx)).To(Succeed())
		}
		Expect(wrong).To(BeEmpty(), "a wrong stamp with no error")
	},
		Entry("checked, pointer log", cesium.WithPointerLog(), cesium.WithReadsChecked()),
		Entry("checked, old layout", cesium.WithReadsChecked()),
	)
})
