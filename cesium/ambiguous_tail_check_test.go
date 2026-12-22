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
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: lasting damage at a committed end", func() {
	DescribeTable("Should retain every record and report damage through a second open",
		func(ctx SpecContext, key cesium.ChannelKey, checked, missing bool) {
			const spare cesium.ChannelKey = 4
			disk := MustSucceed(fault.New(fault.Config{}))
			var mu sync.Mutex
			var reports []error
			open := func(fs xfs.FS, extra ...cesium.Option) (*cesium.DB, func() error) {
				GinkgoHelper()
				opts := []cesium.Option{
					cesium.WithPointerLog(),
					cesium.WithRandom(rand.NewPCG(1, 2)),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						reports = append(reports, err)
					}),
				}
				if checked {
					opts = append(opts, cesium.WithReadsChecked())
				}
				db := openDBOnFS(ctx, fs, append(opts, extra...)...)
				stop := GoRun(ctx, db.Run)
				closeDB := sync.OnceValue(
					func() error { return errors.Join(stop(), db.Close(ctx)) },
				)
				DeferCleanup(func() { Expect(closeDB()).To(Succeed()) })
				return db, closeDB
			}
			db, closeDB := open(disk)
			chs := []testutil.Channel{
				{Key: crashClock, IsIndex: true, DataType: telem.TimestampT},
				{Key: crashData, Index: crashClock, DataType: telem.Uint8T},
				{Key: crashMirror, Index: crashClock, DataType: telem.Uint8T},
				{Key: spare, IsIndex: true, DataType: telem.TimestampT},
			}
			write := func(id uint64, n int) {
				GinkgoHelper()
				payload := make([]byte, n)
				for i := range payload {
					payload[i] = byte(i + int(id))
				}
				Expect(
					commitFrame(
						ctx,
						db,
						telem.TimeStamp(id)*telem.SecondTS,
						telem.MultiFrame(
							[]cesium.ChannelKey{crashClock, crashData, crashMirror},
							[]telem.Series{
								clock(id, n),
								telem.NewSeries(payload),
								telem.NewSeries(reversed(payload)),
							},
						),
						chs...,
					),
				).To(Succeed())
			}
			// The third clock write ends at byte 14728. Its last disk block also holds
			// the start of a fourth write whose entry never reached the log.
			for i, n := range []int{161, 902, 778} {
				write(uint64(i+1), n)
			}
			Expect(
				commitFrame(
					ctx,
					db,
					telem.SecondTS,
					telem.UnaryFrame(spare, telem.NewSeriesSecondsTSV(1, 2)),
					chs...,
				),
			).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(closeDB()).To(Succeed())
			names := segments(image, key)
			Expect(names).To(HaveLen(1))
			name := names[0]
			before := MustSucceed(xfs.ReadFile(image, name))
			at, size := 14673, 14728
			extra := clock(4, 1219).Data
			if key == crashData {
				at, size, extra = 1800, 1841, make([]byte, 1219)
			}
			Expect(before).To(HaveLen(size))
			f := MustSucceed(image.Open(name, os.O_RDWR))
			MustSucceed(f.WriteAt(extra, int64(size)))
			MustSucceed(f.WriteAt([]byte{before[at] ^ 32}, int64(at)))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())

			if missing {
				Expect(image.Remove(name)).To(Succeed())
			}
			var silent []string
			read := func(stage string) {
				GinkgoHelper()
				damaged := telem.SecondTS.Range(4 * telem.SecondTS)
				frame, err := db.Read(ctx, damaged, key)
				if err != nil {
					Expect(err).To(beMarked(place.ErrCorrupt), stage)
					if missing {
						Expect(err).To(MatchError(os.ErrNotExist), stage)
					}
				} else {
					silent = append(silent, stage)
					var data []byte
					for _, s := range frame.Get(key).Series {
						data = append(data, s.Data...)
					}
					want := slices.Clone(before)
					want[at] ^= 32
					Expect(data).To(Equal(want), stage)
					GinkgoWriter.Printf(
						"%s returned %d bytes including %d at %d instead of %d\n",
						stage, len(data), data[at], at, before[at],
					)
				}
				spareFrame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, spare))
				Expect(spareFrame.Get(spare).Len()).To(Equal(int64(2)), stage)
			}
			full := &restartFaultFS{
				FS: image, name: log.Name(1), fault: syscall.ENOSPC, refused: true,
			}
			timer := timetestutil.NewClock(time.Unix(1_000_000, 0))
			db, closeDB = open(full, cesium.WithClock(timer))
			Expect(full.attempts.Load()).To(Equal(int32(1)))
			cfg := cesium.WriterConfig{
				Channels: []cesium.ChannelKey{spare},
				Clock:    spare,
				Start:    5 * telem.SecondTS,
				Types:    testutil.Types(chs...),
			}
			Expect(db.OpenWriter(ctx, cfg)).Error().To(MatchError(syscall.ENOSPC))
			read("pending before the seal")
			Eventually(timer.Pending).Should(Equal(1))
			timer.Advance(time.Second)
			var w *cesium.Writer
			Eventually(func() error {
				var err error
				w, err = db.OpenWriter(ctx, cfg)
				return err
			}).Should(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			for attempt, stage := range []string{"after retry", "second open"} {
				if attempt != 0 {
					db, closeDB = open(image)
				}
				read(stage)
				if attempt == 0 {
					mu.Lock()
					got := slices.Clone(reports)
					mu.Unlock()
					Expect(got).To(ContainElement(beMarked(place.ErrCorrupt)))
					for _, err := range got {
						Expect(
							err.Error(),
						).NotTo(ContainSubstring("dropped the samples"))
					}
					write(5, 2)
				}
				newer := (5 * telem.SecondTS).Range(6 * telem.SecondTS)
				frame := MustSucceed(db.Read(ctx, newer, crashClock, crashData))
				Expect(frame.Get(crashClock).Len()).To(Equal(int64(2)))
				Expect(frame.Get(crashData).Len()).To(Equal(int64(2)))
				Expect(closeDB()).To(Succeed())
				if missing {
					Expect(segments(image, key)).To(HaveLen(1))
				} else {
					Expect(segments(image, key)).To(HaveLen(2))
				}
			}

			// Restoring only the spoiled byte must make all three commits readable.
			// An error on the first read alone would miss the loss of later records.
			if missing {
				Expect(xfs.WriteFile(image, name, before)).To(Succeed())
			}
			f = MustSucceed(image.Open(name, os.O_RDWR))
			MustSucceed(f.WriteAt(before[at:at+1], int64(at)))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
			db, closeDB = open(image)
			for i, n := range []int{161, 902, 778} {
				start := telem.TimeStamp(i+1) * telem.SecondTS
				frame := MustSucceed(
					db.Read(
						ctx,
						start.Range(start+telem.SecondTS),
						crashClock,
						crashData,
						crashMirror,
					),
				)
				for _, k := range []cesium.ChannelKey{crashClock, crashData, crashMirror} {
					Expect(frame.Get(k).Len()).To(Equal(int64(n)))
				}
			}
			Expect(closeDB()).To(Succeed())
			if checked || missing {
				Expect(
					silent,
				).To(BeEmpty(), "known damage was returned without an error")
			}
		},
		Entry("clock with default reads", crashClock, false, false),
		Entry("clock with checked reads", crashClock, true, false),
		Entry("data with default reads", crashData, false, false),
		Entry("data with checked reads", crashData, true, false),
		Entry("missing clock with default reads", crashClock, false, true),
		Entry("missing clock with checked reads", crashClock, true, true),
		Entry("missing data with default reads", crashData, false, true),
		Entry("missing data with checked reads", crashData, true, true),
	)
})

var _ = DescribeTable("Check: a lost trailer with all the data still on disk",
	func(ctx SpecContext, short, checked bool) {
		disk := MustSucceed(fault.New(fault.Config{}))
		const key = crashClock
		db := openDBOnFS(ctx, disk, cesium.WithPointerLog())
		stop := GoRun(ctx, db.Run)
		ch := testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
		samples := clock(1, segment.BlockSize/8)
		Expect(
			commitFrame(ctx, db, telem.SecondTS, telem.UnaryFrame(key, samples), ch),
		).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
		names := segments(image, key)
		Expect(names).To(HaveLen(1))
		f := MustSucceed(image.Open(names[0], os.O_RDWR))
		Expect(MustSucceed(f.Stat()).Size()).To(Equal(int64(segment.BlockSize + 4)))
		if short {
			Expect(f.Truncate(segment.BlockSize)).To(Succeed())
		} else {
			b := make([]byte, 4)
			MustSucceed(f.ReadAt(b, segment.BlockSize))
			b[0] ^= 1
			MustSucceed(f.WriteAt(b, segment.BlockSize))
		}
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())
		original := MustSucceed(xfs.ReadFile(image, names[0]))
		var mu sync.Mutex
		var reports []string
		opts := []cesium.Option{
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				if errors.Is(err, place.ErrCorrupt) {
					reports = append(reports, err.Error())
				}
			}),
		}
		if checked {
			opts = append(opts, cesium.WithReadsChecked())
		}
		for attempt := range 2 {
			db = openDBOnFS(ctx, image, opts...)
			stop = GoRun(ctx, db.Run)
			frame, err := db.Read(ctx, telem.TimeRangeMax, key)
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			Expect(xfs.ReadFile(image, names[0])).To(Equal(original))
			if checked {
				Expect(err).To(MatchError(place.ErrCorrupt))
			} else {
				Expect(err).NotTo(HaveOccurred())
				Expect(frame.Get(key).Series).To(HaveLen(1))
				Expect(frame.Get(key).Series[0].Data).To(Equal(samples.Data))
			}
			if attempt == 0 {
				mu.Lock()
				got := slices.Clone(reports)
				mu.Unlock()
				Expect(got).To(ContainElement(ContainSubstring("trailer")))
			}
		}
	},
	Entry("missing at the end with default reads", true, false),
	Entry("missing at the end with checked reads", true, true),
	Entry("corrupt with default reads", false, false),
	Entry("corrupt with checked reads", false, true),
)

var _ = DescribeTable("Check: placement against a retained clock",
	func(ctx SpecContext, checked bool) {
		const idx, data cesium.ChannelKey = 1, 2
		const stored = 20 * telem.SecondTS
		const changed = stored + 1
		disk := MustSucceed(fault.New(fault.Config{}))
		db := openDBOnFS(ctx, disk, cesium.WithPointerLog())
		stop := StartRun(db.Run)
		chs := []testutil.Channel{
			{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			{Key: data, Index: idx, DataType: telem.Int64T},
		}
		Expect(commitFrame(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
			idx, telem.NewSeriesSecondsTSV(10, 20, 30),
		), chs...)).To(Succeed())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		stop()
		Expect(db.Close(ctx)).To(Succeed())

		// The middle stamp changes by one nanosecond. Both versions still rise,
		// and the first and last stamps still agree with the pointer.
		names := segments(image, idx)
		Expect(names).To(HaveLen(1))
		original := MustSucceed(xfs.ReadFile(image, names[0]))
		Expect(original).To(HaveLen(24))
		setByte := func(value byte) {
			GinkgoHelper()
			f := MustSucceed(image.Open(names[0], os.O_RDWR))
			Expect(f.WriteAt([]byte{value}, 8)).To(Equal(1))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
		}
		setByte(original[8] ^ 1)
		open := func() func() {
			GinkgoHelper()
			opts := []cesium.Option{
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) {
					GinkgoWriter.Printf("open status %v\n", err)
				}),
			}
			if checked {
				opts = append(opts, cesium.WithReadsChecked())
			}
			db = openDBOnFS(ctx, image, opts...)
			stop := StartRun(db.Run)
			closeDB := sync.OnceFunc(func() {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			})
			DeferCleanup(closeDB)
			return closeDB
		}
		overlap := func() {
			GinkgoHelper()
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx},
				Clock:    idx,
				Start:    stored,
				Types:    testutil.Types(chs...),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("write conflict")),
			))
		}
		closeDB := open()
		overlap()
		err := commitFrame(
			ctx,
			db,
			changed,
			telem.UnaryFrame(data, telem.NewSeriesV[int64](42)),
			chs...,
		)
		if err != nil {
			Expect(err).To(MatchError(place.ErrCorrupt))
		}
		GinkgoWriter.Printf(
			"placement at %d, checked=%t, error=%v\n",
			changed,
			checked,
			err,
		)
		keys := []cesium.ChannelKey{idx, data}
		Expect(
			commitFrame(
				ctx,
				db,
				40*telem.SecondTS,
				telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(40, 50), telem.NewSeriesV[int64](4, 5),
				}),
				chs...,
			),
		).To(Succeed())
		for attempt := range 3 {
			if attempt == 2 {
				setByte(original[8])
			}
			if attempt > 0 {
				closeDB = open()
				overlap()
			}
			later := (40 * telem.SecondTS).Range(51 * telem.SecondTS)
			fr := MustSucceed(db.Read(ctx, later, keys...))
			Expect(fr.Get(data).Series).To(ConsistOf(MatchSeriesDataV[int64](4, 5)))
			Expect(fr.Get(idx).Series).To(ConsistOf(
				MatchSeriesDataV(40*telem.SecondTS, 50*telem.SecondTS),
			))
			if attempt == 2 {
				all := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
				for _, s := range all.Get(idx).Series {
					GinkgoWriter.Printf(
						"restored clock %d: %v\n",
						s.Alignment,
						s.Unmarshal[telem.TimeStamp](),
					)
				}
				for _, s := range all.Get(data).Series {
					GinkgoWriter.Printf(
						"restored data %d: %v\n",
						s.Alignment,
						s.Unmarshal[int64](),
					)
				}
				Expect(all.Get(idx).Len()).To(Equal(int64(5)))
				if err != nil {
					Expect(all.Get(data).Len()).To(Equal(int64(2)))
				}
			}
			for _, at := range []telem.TimeStamp{stored, changed} {
				fr, readErr := db.Read(ctx, at.Range(at+1), keys...)
				GinkgoWriter.Printf("open %d at %d error=%v\n", attempt, at, readErr)
				if readErr != nil {
					Expect(readErr).To(MatchError(place.ErrCorrupt))
					Expect(attempt).To(BeNumerically("<", 2))
					continue
				}
				GinkgoWriter.Printf(
					"stamps=%d values=%d\n",
					fr.Get(idx).Len(),
					fr.Get(data).Len(),
				)
				if err != nil {
					Expect(fr.Get(data).Len()).To(BeZero())
				}
			}
			closeDB()
		}
		if checked {
			Expect(err).To(MatchError(place.ErrCorrupt))
		}
	},
	Entry("with checked reads", true),
	Entry("with default reads", false),
)
