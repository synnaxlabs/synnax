// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// spaceFS is a vfs.FS on a disk whose free space the spec sets. It records each error
// that a storage layer raises and clears.
type spaceFS struct {
	vfs.FS
	mu    sync.Mutex
	free  telem.Size
	total telem.Size
	// kvFree is the free space of the disk of the key-value store when that store has a
	// disk of its own, and 0 when it shares one with the telemetry.
	kvFree telem.Size
	err    error
	// reads counts the readings for the directory of the telemetry. Pebble reads the
	// space for its own.
	reads   int
	raised  []error
	cleared []error
}

func (f *spaceFS) GetDiskUsage(dir string) (vfs.DiskUsage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if filepath.Base(dir) == "cesium" {
		f.reads++
	}
	free := f.free
	if filepath.Base(dir) == "kv" && f.kvFree > 0 {
		free = f.kvFree
	}
	return vfs.DiskUsage{
		AvailBytes: uint64(free),
		TotalBytes: uint64(f.total),
	}, f.err
}

func (f *spaceFS) readings() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *spaceFS) set(free telem.Size, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.free, f.err = free, err
}

func (f *spaceFS) take(size telem.Size) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.free -= size
}

func (f *spaceFS) raise(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.raised = append(f.raised, err)
}

func (f *spaceFS) clear(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared = append(f.cleared, err)
}

// events returns the errors that were raised and cleared since the last call.
func (f *spaceFS) events() (raised, cleared []error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raised, cleared = f.raised, f.cleared
	f.raised, f.cleared = nil, nil
	return raised, cleared
}

var _ = Describe("Free space of the disk", func() {
	const (
		gb    = telem.Gigabyte
		total = 1000 * gb
	)
	var (
		start time.Time
		clock *timetestutil.Clock
		disk  *spaceFS
	)
	BeforeEach(func() {
		start = time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)
		clock = timetestutil.NewClock(start)
		disk = &spaceFS{FS: vfs.NewMem(), free: 500 * gb, total: total}
	})
	open := func(ctx context.Context, cfgs ...storage.LayerConfig) *storage.Layer {
		GinkgoHelper()
		l := MustOpenContext(storage.OpenLayer(ctx, append([]storage.LayerConfig{{
			Dirname:      "data",
			Version:      "0.0.0",
			KVFS:         disk,
			TSFS:         xfs.NewMem(),
			LogFileSize:  LogFileSize,
			Clock:        clock,
			ErrorHandler: disk.raise,
			ClearHandler: disk.clear,
		}}, cfgs...)...))
		StartRun(l.Run)
		return l
	}
	// settle waits until the layer applied its last reading and set the timer of the
	// next one, so no reading sees a later change of the disk or the clock.
	settle := func() {
		GinkgoHelper()
		Eventually(clock.Deadlines).
			WithPolling(50 * time.Microsecond).
			Should(ContainElement(clock.Now().Add(time.Second)))
	}
	// read moves the clock to the first reading after d and waits until it applies.
	read := func(d time.Duration) {
		GinkgoHelper()
		settle()
		clock.Advance(d + time.Second)
		settle()
	}
	DescribeTable("Should stop saving at the reserve, and start again at 1.25 times it",
		func(
			ctx SpecContext,
			size telem.Size,
			cfg storage.LayerConfig,
			reserve telem.Size,
		) {
			disk.total, disk.free = size, reserve+1
			l := open(ctx, cfg)
			Expect(l.DiskFull()).To(BeFalse())
			disk.set(reserve, nil)
			read(0)
			Expect(l.DiskFull()).To(BeTrue())
			disk.set(reserve+reserve/4, nil)
			read(0)
			Expect(l.DiskFull()).To(BeTrue())
			disk.set(reserve+reserve/4+1, nil)
			read(0)
			Expect(l.DiskFull()).To(BeFalse())
		},
		Entry("of 1 GB on a large disk", total, storage.LayerConfig{}, gb),
		Entry("of 5 % of a small disk", 2*gb, storage.LayerConfig{}, gb/10),
		Entry("of the config", total,
			storage.LayerConfig{DiskReserve: new(40 * gb)}, 40*gb),
	)

	It("Should report the stop once, again after a minute, and the new start", func(
		ctx SpecContext,
	) {
		l := open(ctx)
		Expect(disk.events()).To(BeEmpty())
		disk.set(gb, nil)
		read(time.Minute)
		raised, _ := disk.events()
		Expect(raised).To(HaveLen(1))
		Expect(raised[0]).To(MatchError(storage.ErrDiskFull))
		read(0)
		again, _ := disk.events()
		Expect(again).To(BeEmpty())
		read(time.Minute)
		again, cleared := disk.events()
		Expect(again).To(Equal(raised))
		Expect(cleared).To(BeEmpty())
		disk.set(500*gb, nil)
		read(0)
		again, cleared = disk.events()
		Expect(again).To(BeEmpty())
		Expect(cleared).To(ConsistOf(MatchError(storage.ErrDiskFull)))
		Expect(l.DiskFull()).To(BeFalse())
	})

	It("Should report a disk that is full at the open before any write", func(
		ctx SpecContext,
	) {
		disk.free = 0
		l := open(ctx)
		Expect(l.DiskFull()).To(BeTrue())
		raised, _ := disk.events()
		Expect(raised).To(ConsistOf(
			storage.DiskFullError{Since: telem.NewTimeStamp(start)},
		))
	})

	It("Should refuse a backup that could bring the disk to the reserve", func(
		ctx SpecContext,
	) {
		disk.free = gb + 1
		l := open(ctx)
		Expect(l.DiskFull()).To(BeFalse())
		var archive bytes.Buffer
		Expect(l.WriteBackup(ctx, &archive)).To(SatisfyAll(
			MatchError(storage.ErrDiskFull),
			MatchError(MatchRegexp(
				`^a backup needs 100[1-9] MB of free space, `+
					`and the disk of the Core has 1000 MB$`,
			)),
		))
		Expect(archive.Len()).To(BeZero())
		disk.set(2*gb, nil)
		Expect(l.WriteBackup(ctx, &archive)).To(Succeed())
	})

	It("Should go on saving when it has no room for a file of another layer", func(
		ctx SpecContext,
	) {
		disk.free = gb + gb/2
		l := open(ctx)
		Expect(l.CheckRoom(0)).To(MatchError(storage.ErrDiskFull))
		read(0)
		Expect(l.DiskFull()).To(BeFalse())
	})

	It("Should check the disk of the key-value store before a backup", func(
		ctx SpecContext,
	) {
		disk.free = 500 * gb
		disk.kvFree = gb + 1
		l := open(ctx)
		Expect(l.WriteBackup(ctx, io.Discard)).To(MatchError(storage.ErrDiskFull))
	})

	It("Should refuse a backup when it cannot read the free space", func(
		ctx SpecContext,
	) {
		l := open(ctx)
		disk.set(500*gb, syscall.EIO)
		Expect(l.WriteBackup(ctx, io.Discard)).To(MatchError(syscall.EIO))
	})

	It("Should keep its state over a reading that fails", func(ctx SpecContext) {
		l := open(ctx)
		disk.set(0, nil)
		read(0)
		disk.set(0, syscall.EIO)
		read(0)
		Expect(l.DiskFull()).To(BeTrue())
		disk.set(500*gb, nil)
		read(0)
		Expect(l.DiskFull()).To(BeFalse())
	})

	DescribeTable("Should never stop saving", func(
		ctx SpecContext,
		cfg storage.LayerConfig,
		err error,
	) {
		disk.free, disk.err = 0, err
		Expect(open(ctx, cfg).DiskFull()).To(BeFalse())
		raised, _ := disk.events()
		Expect(raised).To(BeEmpty())
	},
		Entry("with a reserve of zero",
			storage.LayerConfig{DiskReserve: new(telem.Size(0))}, nil),
		Entry("in memory", storage.LayerConfig{InMemory: new(true)}, nil),
		Entry("on a file system that has no disk",
			storage.LayerConfig{}, vfs.ErrUnsupported),
	)

	It("Should keep the type and the message of ErrDiskFull over the wire", func() {
		codec := errors.NewCodec(storage.ErrorProvider())
		sent := codec.Encode(errors.Wrap(storage.ErrDiskFull, "writer"), false)
		Expect(sent.Type).To(Equal("sy.storage.full"))
		got := codec.Decode(sent)
		Expect(got).To(MatchError(storage.ErrDiskFull))
		Expect(got).To(MatchError(ContainSubstring("no space left on device")))
		Expect(got).ToNot(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should tell the space of the disk as of the newest reading",
		func(ctx SpecContext, cfg storage.LayerConfig, reserve telem.Size) {
			l := open(ctx, cfg)
			space := storage.DiskSpace{Size: total, Free: 500 * gb, Reserve: reserve}
			Expect(MustBeOK(l.DiskSpace())).To(Equal(space))
			settle()
			disk.set(300*gb, nil)
			read(0)
			space.Free = 300 * gb
			Expect(MustBeOK(l.DiskSpace())).To(Equal(space))
			disk.set(200*gb, vfs.ErrUnsupported)
			read(0)
			Expect(MustBeOK(l.DiskSpace())).To(Equal(space))
		},
		Entry("with the default reserve", storage.LayerConfig{}, gb),
		Entry("with a reserve of zero",
			storage.LayerConfig{DiskReserve: new(telem.Size(0))}, telem.Size(0)),
	)

	DescribeTable("Should tell whether there is room for a write that nobody waits for",
		func(free, reserve telem.Size, hasRoom bool) {
			space := storage.DiskSpace{Size: total, Free: free, Reserve: reserve}
			Expect(space.HasBackgroundRoom()).To(Equal(hasRoom))
		},
		Entry("above twice the reserve", 2*gb+1, gb, true),
		Entry("at twice the reserve", 2*gb, gb, false),
		Entry("below the reserve", gb/2, gb, false),
		Entry("with a reserve of zero", telem.Size(1), telem.Size(0), true),
	)

	DescribeTable("Should tell no space without a disk", func(
		ctx SpecContext,
		cfg storage.LayerConfig,
		err error,
	) {
		disk.err = err
		_, ok := open(ctx, cfg).DiskSpace()
		Expect(ok).To(BeFalse())
	},
		Entry("in memory", storage.LayerConfig{InMemory: new(true)}, nil),
		Entry("on a file system that has no disk",
			storage.LayerConfig{}, vfs.ErrUnsupported),
	)

	It("Should never report a Layer that OpenLayer did not open", func() {
		l := &storage.Layer{}
		Expect(l.DiskFull()).To(BeFalse())
		_, ok := l.DiskSpace()
		Expect(ok).To(BeFalse())
	})

	It("Should refuse a negative reserve", func(ctx SpecContext) {
		Expect(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			DiskReserve: new(telem.Size(-1)),
		})).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("disk_reserve: must not be negative")),
		))
	})

	Describe("at a rate", func() {
		// fill takes size from the disk each hour, for n hours.
		fill := func(n int, size telem.Size) {
			GinkgoHelper()
			for range n {
				disk.take(size)
				read(time.Hour)
			}
		}

		// fillMinutes takes what size returns for each minute of d from the disk.
		fillMinutes := func(d time.Duration, size func(minute int) telem.Size) {
			GinkgoHelper()
			for minute := range int(d / time.Minute) {
				disk.take(size(minute))
				read(time.Minute)
			}
		}
		// within returns size for the minutes from from to to, and else none.
		within := func(from, to int, size telem.Size) func(int) telem.Size {
			return func(minute int) telem.Size {
				if minute >= from && minute < to {
					return size
				}
				return 0
			}
		}

		It("Should warn under 7 days ahead, once for each day", func(ctx SpecContext) {
			open(ctx)
			// 397 GB last 5.5 days at 3 GB an hour, four times as long as that fall.
			fill(33, 3*gb)
			Expect(disk.events()).To(BeEmpty())
			fill(1, 3*gb)
			raised, cleared := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 5}}))
			Expect(raised[0]).To(MatchError(storage.ErrDiskLow))
			Expect(cleared).To(BeEmpty())
			fill(24, 3*gb)
			raised, _ = disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 4}}))
		})

		It("Should tell when the disk is full", func(ctx SpecContext) {
			l := open(ctx)
			fullIn := func() *telem.TimeSpan {
				GinkgoHelper()
				return MustBeOK(l.DiskSpace()).FullIn
			}
			// 499 GB last 19.96 hours at 25 GB an hour, and the fall must take a fifth.
			fill(3, 25*gb)
			Expect(fullIn()).To(BeNil())
			fill(5, 25*gb)
			Expect(fullIn()).To(HaveValue(
				BeNumerically("~", 11.96*float64(telem.Hour), telem.Minute),
			))
			disk.set(gb, nil)
			read(0)
			Expect(fullIn()).To(HaveValue(BeZero()))
			disk.set(900*gb, nil)
			read(0)
			Expect(fullIn()).To(BeNil())
			fill(8, 100*gb)
			Expect(fullIn()).ToNot(BeNil())
			fill(8, 0)
			Expect(fullIn()).To(BeNil())
		})

		It("Should warn of a fast fall within 10 minutes", func(ctx SpecContext) {
			open(ctx)
			fillMinutes(time.Hour, within(0, 0, 0))
			fillMinutes(10*time.Minute, within(0, 10, 15*gb))
			raised, _ := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 0}}))
		})

		DescribeTable("Should not warn of a disk that stays far from full",
			func(ctx SpecContext, free telem.Size, size func(minute int) telem.Size) {
				disk.set(free, nil)
				open(ctx)
				fillMinutes(5*time.Hour, size)
				Expect(disk.events()).To(BeEmpty())
			},
			Entry("after one large file", 210*gb, within(60, 61, 50*gb)),
			Entry("after a build of 10 minutes", 210*gb, within(60, 70, 3*gb)),
			Entry("with 20 GB in each hour that a cleanup deletes", 100*gb,
				func(minute int) telem.Size {
					size := 20 * gb / 60
					if minute%60 == 59 {
						return size - 20*gb
					}
					return size
				}),
			Entry("with more free space each minute", 210*gb, within(0, 300, -gb)),
		)

		It("Should not warn 7 days ahead or more", func(ctx SpecContext) {
			open(ctx)
			// At the end, 400 GB last 8.3 days.
			fill(50, 2*gb)
			Expect(disk.events()).To(BeEmpty())
		})

		It("Should keep the warning at night when a Core records by day", func(
			ctx SpecContext,
		) {
			open(ctx)
			for range 5 {
				fill(8, 10*gb)
				fill(16, 0)
			}
			raised, cleared := disk.events()
			Expect(raised).To(Equal([]error{
				storage.DiskLowError{Days: 1}, storage.DiskLowError{Days: 0},
			}))
			Expect(cleared).To(BeEmpty())
		})

		It("Should clear the warning some time after the fall ends", func(
			ctx SpecContext,
		) {
			open(ctx)
			fillMinutes(20*time.Minute, within(0, 20, 15*gb))
			raised, _ := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 0}}))
			fillMinutes(30*time.Minute, within(0, 0, 0))
			_, cleared := disk.events()
			Expect(cleared).To(BeEmpty())
			fillMinutes(30*time.Minute, within(0, 0, 0))
			_, cleared = disk.events()
			Expect(cleared).To(ConsistOf(MatchError(storage.ErrDiskLow)))
		})

		It(
			"Should warn of more days once the fall slows, and clear it after the hold",
			func(
				ctx SpecContext,
			) {
				open(ctx)
				fill(12, 10*gb)
				raised, _ := disk.events()
				Expect(raised).To(HaveExactElements(storage.DiskLowError{Days: 1}))
				fill(60, 3*gb)
				raised, cleared := disk.events()
				Expect(raised).To(ContainElement(storage.DiskLowError{Days: 3}))
				Expect(cleared).To(BeEmpty())
				// 180 GB last 30 days.
				fill(40, gb/4)
				_, cleared = disk.events()
				Expect(cleared).To(ConsistOf(MatchError(storage.ErrDiskLow)))
			},
		)

		It("Should warn once while a file comes and goes", func(ctx SpecContext) {
			open(ctx)
			fillMinutes(34*time.Hour, func(minute int) telem.Size {
				if minute%2 == 0 {
					return gb/20 - gb/2
				}
				return gb/20 + gb/2
			})
			raised, cleared := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 5}}))
			Expect(cleared).To(BeEmpty())
		})

		It("Should go by the fast end of a fall that speeds up", func(ctx SpecContext) {
			open(ctx)
			fill(34, 3*gb)
			fill(4, 20*gb)
			raised, _ := disk.events()
			Expect(raised).ToNot(BeEmpty())
			Expect(raised[len(raised)-1]).To(Equal(storage.DiskLowError{Days: 0}))
		})

		It("Should not forecast from before the disk was full", func(ctx SpecContext) {
			open(ctx)
			fill(4, 100*gb)
			disk.set(0, nil)
			read(0)
			disk.events()
			disk.set(2*gb, nil)
			read(time.Hour)
			read(time.Minute)
			raised, _ := disk.events()
			Expect(raised).To(BeEmpty())
		})

		It("Should warn of more days an hour after a delete", func(ctx SpecContext) {
			open(ctx)
			fill(12, 10*gb)
			raised, _ := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 1}}))
			// At 10 GB an hour, 989 GB last 4.1 days.
			disk.set(990*gb, nil)
			read(time.Minute)
			read(58 * time.Minute)
			raised, _ = disk.events()
			Expect(raised).To(BeEmpty())
			read(2 * time.Minute)
			raised, cleared := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 4}}))
			Expect(cleared).To(BeEmpty())
		})

		It("Should clear the warning an hour after a delete gives over 7 days", func(
			ctx SpecContext,
		) {
			open(ctx)
			fill(36, 3*gb)
			raised, _ := disk.events()
			Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 5}}))
			disk.set(900*gb, nil)
			read(time.Minute)
			read(58 * time.Minute)
			_, cleared := disk.events()
			Expect(cleared).To(BeEmpty())
			read(2 * time.Minute)
			_, cleared = disk.events()
			Expect(cleared).To(ConsistOf(MatchError(storage.ErrDiskLow)))
		})

		It("Should only count down while a cleanup each hour gives room", func(
			ctx SpecContext,
		) {
			disk.set(401*gb, nil)
			open(ctx)
			fillMinutes(24*time.Hour, func(minute int) telem.Size {
				if minute%60 == 59 {
					return gb - 57*gb
				}
				return gb
			})
			raised, cleared := disk.events()
			Expect(raised).To(Equal([]error{
				storage.DiskLowError{Days: 2}, storage.DiskLowError{Days: 1},
			}))
			Expect(cleared).To(BeEmpty())
		})

		// cleanHourly takes size in each hour, and gives it back in the last minute.
		cleanHourly := func(size telem.Size) func(int) telem.Size {
			return func(minute int) telem.Size {
				if minute%60 == 59 {
					return size/60 - size
				}
				return size / 60
			}
		}

		DescribeTable(
			"Should warn once of files that a cleanup deletes each hour",
			func(
				ctx SpecContext,
				free telem.Size,
				size func(minute int) telem.Size,
				end OmegaMatcher,
			) {
				disk.set(free+gb, nil)
				open(ctx)
				fillMinutes(10*time.Hour, size)
				raised, cleared := disk.events()
				Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 0}}))
				Expect(cleared).To(end)
			},
			Entry("and clear it with room to miss one", 150*gb, cleanHourly(60*gb),
				ConsistOf(MatchError(storage.ErrDiskLow))),
			Entry(
				"and keep it without that room",
				100*gb,
				cleanHourly(60*gb),
				BeEmpty(),
			),
			Entry("and clear it when they come in 10 minutes", 150*gb,
				func(minute int) telem.Size {
					switch minute %= 60; {
					case minute < 10:
						return 5 * gb
					case minute == 14:
						return -50 * gb
					default:
						return 0
					}
				}, ConsistOf(MatchError(storage.ErrDiskLow))),
		)

		It("Should warn each time a test fills the disk after a delete", func(
			ctx SpecContext,
		) {
			disk.set(103*gb, nil)
			open(ctx)
			for range 3 {
				fillMinutes(45*time.Minute, func(minute int) telem.Size {
					switch {
					case minute < 10:
						return 10 * gb
					case minute == 14:
						return -100 * gb
					default:
						return 0
					}
				})
			}
			raised, _ := disk.events()
			low := storage.DiskLowError{Days: 0}
			Expect(raised).To(Equal([]error{low, low, low}))
		})

		DescribeTable(
			"Should warn at once of a fall after a delete",
			func(
				ctx SpecContext, reserve, free, freed telem.Size, rest time.Duration,
			) {
				disk.set(free+reserve, nil)
				open(ctx, storage.LayerConfig{DiskReserve: new(reserve)})
				fillMinutes(2*time.Hour, within(0, 0, 0))
				disk.take(-freed)
				fillMinutes(rest, within(0, 0, 0))
				fillMinutes(30*time.Minute, within(0, 30, 100*gb/60))
				raised, _ := disk.events()
				Expect(raised).To(Equal([]error{storage.DiskLowError{Days: 0}}))
			},
			Entry(
				"on a disk that was nearly full",
				gb,
				30*gb,
				100*gb,
				time.Duration(0),
			),
			Entry("2 hours before", gb, 100*gb, 90*gb, 2*time.Hour),
			Entry("with a large reserve", 100*gb, 30*gb, 100*gb, time.Duration(0)),
		)

		It("Should replace the warning when the disk is full", func(ctx SpecContext) {
			open(ctx)
			fill(4, 100*gb)
			raised, _ := disk.events()
			Expect(raised).To(HaveLen(1))
			disk.set(0, nil)
			read(0)
			raised, cleared := disk.events()
			Expect(raised).To(ConsistOf(MatchError(storage.ErrDiskFull)))
			Expect(cleared).To(ConsistOf(MatchError(storage.ErrDiskLow)))
		})
	})
})
