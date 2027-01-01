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
	"math"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// oldPathsOf returns the paths of the old data files under fs that hold bytes. It fails
// when a file goes while it reads.
func oldPathsOf(fs xfs.FS) ([]string, error) {
	files, err := treeOf(fs)
	if err != nil {
		return nil, err
	}
	var olds []string
	for name, b := range files {
		n, ok := strings.CutSuffix(path.Base(name), ".domain")
		if _, err := strconv.ParseUint(n, 10, 16); ok && err == nil && len(b) > 0 {
			olds = append(olds, name)
		}
	}
	slices.Sort(olds)
	return olds, nil
}

var _ = Describe("Copies of old data files", func() {
	const (
		oldIndex cesium.ChannelKey = 1
		oldData  cesium.ChannelKey = 2
		// oldSamples is a count whose samples take 8 blocks.
		oldSamples = 8 * blockSamples
		// oldBound is the most pointers of a segment, so a file with more of them holds
		// several segments.
		oldBound = 4096
	)
	var (
		disk *fault.FS
		errs *errorLog
		keys = []cesium.ChannelKey{oldIndex, oldData}
	)
	BeforeEach(func() {
		disk, errs = MustSucceed(fault.New(fault.Config{})), &errorLog{}
	})
	roomy := func() telem.Size { return math.MaxInt64 }
	// options returns opts after those of a DB with fast copies, and with
	// WithVersion0Rewritable and room when room is not nil.
	options := func(room func() telem.Size, opts ...cesium.Option) []cesium.Option {
		all := []cesium.Option{
			cesium.WithGCConfig(rewrite.GCConfig{Rate: math.MaxInt64}),
			errs.handler(),
		}
		if room != nil {
			all = append(
				all,
				cesium.WithVersion0Rewritable(),
				cesium.WithRewriteRoom(room),
			)
		}
		return append(all, opts...)
	}
	open := func(
		ctx context.Context,
		room func() telem.Size,
		opts ...cesium.Option,
	) (*cesium.DB, func()) {
		GinkgoHelper()
		return openConverted(ctx, disk, options(room, opts...)...)
	}
	// check opens disk without the option and closes it once each of keys has n checked
	// segments, and returns the samples of keys.
	check := func(
		ctx context.Context,
		n int,
		opts ...cesium.Option,
	) map[cesium.ChannelKey][]byte {
		GinkgoHelper()
		db, closeDB := open(ctx, nil, opts...)
		Eventually(func() (map[cesium.ChannelKey]int, error) {
			return checkFiles(disk, keys...)
		}).Should(HaveEach(n))
		held := bytesOf(ctx, db, keys)
		closeDB()
		return held
	}
	olds := func() ([]string, error) { return oldPathsOf(disk) }
	copyOf := func() *fault.FS {
		GinkgoHelper()
		disk.Writeback()
		return MustSucceed(disk.Crash(fault.CrashConfig{RunKey: 1}))
	}
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// valueAt returns sample i of the data channel, its position by default.
	var valueAt func(i int) float64
	BeforeEach(func() { valueAt = func(i int) float64 { return float64(i) } })
	// noise makes the samples of the data channel random, so that no method shrinks
	// them.
	noise := func() {
		r := rand.New(rand.NewPCG(3, 4))
		valueAt = func(int) float64 { return r.NormFloat64() }
	}
	// writeAt writes to disk, in the old layout, the index and the data channel with a
	// sample at each of stamps, each channel in one file, with each samples a pointer.
	writeAt := func(stamps []telem.TimeStamp, each int) {
		GinkgoHelper()
		n := len(stamps)
		values := make([]float64, n)
		for i := range n {
			values[i] = valueAt(i)
		}
		ptrs := make([]oldlayout.Pointer, 0, n/each)
		for i := 0; i < n; i += each {
			ptrs = append(ptrs, oldlayout.Pointer{
				Start:  stamps[i],
				End:    stamps[i+each-1] + 1,
				File:   1,
				Offset: uint32(8 * i),
				Size:   uint32(8 * each),
			})
		}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      oldIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(stamps).Data},
		}, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "data",
				Key:      oldData,
				Index:    oldIndex,
				DataType: telem.Float64T,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(values).Data},
		})).To(Succeed())
	}
	// secondsTo returns the stamps of the n seconds from second 1 on.
	secondsTo := func(n int) []telem.TimeStamp {
		stamps := make([]telem.TimeStamp, n)
		for i := range n {
			stamps[i] = stamp(i)
		}
		return stamps
	}
	// write is writeAt for each of n seconds from second 1 on, in one pointer.
	write := func(n int) {
		GinkgoHelper()
		writeAt(secondsTo(n), n)
	}

	It("Should replace each old data file with files of new data and keep each sample",
		func(ctx SpecContext) {
			write(oldSamples)
			held := check(ctx, 1)
			Expect(olds()).To(Equal([]string{"1/1.domain", "2/1.domain"}))
			db, closeDB := open(ctx, roomy)
			Eventually(olds).Should(BeEmpty())
			Eventually(func() (map[cesium.ChannelKey]int, error) {
				return checkFiles(disk, keys...)
			}).Should(HaveEach(0))
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			closeDB()
			// The replay of the copies does not depend on the option.
			for _, room := range []func() telem.Size{nil, roomy} {
				db, closeDB = open(ctx, room)
				Expect(bytesOf(ctx, db, keys)).To(Equal(held))
				closeDB()
			}
			Expect(errs.sent()).To(BeEmpty())
		})

	DescribeTable("Should keep each sample of a root that Core 0.62.0 wrote", func(
		ctx SpecContext,
		name string,
	) {
		root := oldRootOf(name)
		held := heldBy(ctx, root)
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		Expect(olds()).ToNot(BeEmpty())
		// The conversion, the checks, and the copies are one start here.
		db, closeDB := open(ctx, roomy)
		Eventually(olds).Should(BeEmpty())
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
		db, closeDB = open(ctx, roomy, cesium.WithReadsChecked())
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
		Expect(errs.sent()).To(BeEmpty())
	},
		Entry("one writer", "one-writer"),
		Entry("two writers", "two-writers"),
		Entry("three samples", "three-samples"),
	)

	It("Should pack the copy of data, and of a clock whose stamps encode to no "+
		"progression", func(ctx SpecContext) {
		// Stamps with no two equal steps encode to no progression.
		stamps := make([]telem.TimeStamp, oldSamples)
		jitter := rand.New(rand.NewPCG(1, 2))
		for i := range stamps {
			stamps[i] = stamp(i) + telem.TimeStamp(jitter.IntN(1e8))
		}
		writeAt(stamps, len(stamps))
		held := check(ctx, 1)
		var created atomic.Int32
		fs := createFS{FS: disk, onCreate: func(name string) {
			if strings.HasSuffix(name, ".seg") {
				created.Add(1)
			}
		}}
		_, closeDB := openConverted(ctx, fs, options(roomy)...)
		// The copy of the clock takes a failed try as progressions and a packed file,
		// and that of the data a packed file.
		Eventually(created.Load).Should(BeEquivalentTo(3))
		Eventually(olds).Should(BeEmpty())
		closeDB()
		db, _ := openConverted(ctx, fs, options(roomy)...)
		Consistently(created.Load).Should(BeEquivalentTo(3))
		Expect(bytesOf(ctx, db, keys)).To(Equal(held))
		for _, key := range keys {
			Expect(segmentSizes(disk, key)).
				To(ConsistOf(BeNumerically("<=", 8*oldSamples*4/5)))
		}
		Expect(errs.sent()).To(BeEmpty())
	})

	DescribeTable("Should keep the copy of a clock that repeats stamps raw, and read "+
		"from inside it as before",
		func(ctx SpecContext, each int) {
			// The groups of equal stamps cross the edges of the blocks.
			stamps := make([]telem.TimeStamp, oldSamples)
			jitter := rand.New(rand.NewPCG(1, 2))
			var last telem.TimeStamp
			for i := range stamps {
				if i == 0 || (i+1)%each == 0 {
					last = stamp((i+1)/each) + telem.TimeStamp(jitter.IntN(1e8))
				}
				stamps[i] = last
			}
			writeAt(stamps, len(stamps))
			var (
				middle = stamps[3*blockSamples+77]
				edge   = stamps[4*blockSamples]
				parts  = []telem.TimeRange{
					middle.Range(telem.TimeStampMax),
					edge.Range(telem.TimeStampMax),
					telem.TimeStamp(0).Range(middle),
				}
			)
			db, closeDB := open(ctx, nil)
			Eventually(func() (map[cesium.ChannelKey]int, error) {
				return checkFiles(disk, keys...)
			}).Should(HaveEach(1))
			held := bytesIn(ctx, db, keys, parts...)
			closeDB()
			db, _ = open(ctx, roomy)
			Eventually(olds).Should(BeEmpty())
			Expect(bytesIn(ctx, db, keys, parts...)).To(Equal(held))
			Expect(segmentSizes(disk, oldIndex)).
				To(ConsistOf(BeNumerically(">", 8*oldSamples)))
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("twice", 2),
		Entry("ten times", 10),
	)

	It("Should copy data that no method shrinks raw, and try to pack the copy once",
		func(ctx SpecContext) {
			noise()
			write(oldSamples)
			held := check(ctx, 1)
			var created atomic.Int32
			fs := createFS{FS: disk, onCreate: func(name string) {
				if strings.HasSuffix(name, ".seg") {
					created.Add(1)
				}
			}}
			_, closeDB := openConverted(ctx, fs, options(roomy)...)
			Eventually(olds).Should(BeEmpty())
			closeDB()
			// The copy of the clock took a file of progressions. That of the data took
			// a failed try and a raw file, and the raw file takes one more try.
			_, closeDB = openConverted(ctx, fs, options(roomy)...)
			Eventually(created.Load).Should(BeEquivalentTo(4))
			closeDB()
			db, _ := openConverted(ctx, fs, options(roomy)...)
			Consistently(created.Load).Should(BeEquivalentTo(4))
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			Expect(segmentSizes(disk, oldData)).
				To(ConsistOf(BeNumerically(">", 8*oldSamples)))
			Expect(errs.sent()).To(BeEmpty())
		})

	It(
		"Should copy each file raw with encoding off, and pack the copies once it is on "+
			"again",
		func(ctx SpecContext) {
			write(oldSamples)
			held := check(ctx, 1)
			_, closeDB := open(ctx, roomy, cesium.WithEncodingDisabled())
			Eventually(olds).Should(BeEmpty())
			closeDB()
			for _, key := range keys {
				Expect(segmentSizes(disk, key)).
					To(ConsistOf(BeNumerically(">", 8*oldSamples)))
			}
			db, _ := open(ctx, roomy)
			for _, key := range keys {
				Eventually(func() []int64 { return segmentSizes(disk, key) }).
					Should(ConsistOf(BeNumerically("<=", 8*oldSamples*4/5)))
			}
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			Expect(errs.sent()).To(BeEmpty())
		},
	)

	It("Should change no file of the old layout without the option",
		func(ctx SpecContext) {
			write(oldSamples)
			before := MustSucceed(oldFiles(disk))
			db, closeDB := open(ctx, nil)
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				stamp(0).Range(stamp(oldSamples/2)),
			)).To(Succeed())
			closeDB()
			_, closeDB = open(ctx, nil)
			closeDB()
			Expect(sameOld(disk, before)).To(Succeed())
		})

	It("Should give back the space of a delete from an old data file",
		func(ctx SpecContext) {
			write(oldSamples)
			check(ctx, 1)
			db, _ := open(ctx, func() telem.Size { return 0 })
			before := MustSucceed(db.DiskSize(ctx))
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				stamp(0).Range(stamp(oldSamples/2)),
			)).To(Succeed())
			held := bytesOf(ctx, db, keys)
			Eventually(olds).Should(BeEmpty())
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			Expect(MustSucceed(db.DiskSize(ctx))).To(BeNumerically("<", before*6/10))
		})

	Describe("Files with several segments", func() {
		const n = 2*oldBound + 1
		var stamps []telem.TimeStamp
		BeforeEach(func() {
			keys = []cesium.ChannelKey{oldIndex}
			DeferCleanup(func() { keys = []cesium.ChannelKey{oldIndex, oldData} })
			stamps = writeOldIndex(disk, n)
		})

		It("Should replace the segments that a part holds, and replay the copies",
			func(ctx SpecContext) {
				// The part size of 1 byte moves each sealed record to a part at the
				// first switch, which the open asks for.
				part := cesium.WithPartSize(1)
				held := check(ctx, 3, part)
				_, closeDB := open(ctx, nil, part)
				Eventually(disk.Exists).WithArguments(partFile).Should(BeTrue())
				closeDB()
				db, closeDB := open(ctx, roomy, part)
				Eventually(olds).Should(BeEmpty())
				Expect(bytesOf(ctx, db, keys)).To(Equal(held))
				closeDB()
				for range 2 {
					db, closeDB = open(ctx, nil, part)
					Expect(bytesOf(ctx, db, keys)).To(Equal(held))
					closeDB()
				}
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should copy no segment of a file with one that failed its check", func(
			ctx SpecContext,
		) {
			// Only the last segment reaches the second block of the file.
			on := fstestutil.Intercept(disk)
			reads := readsOf("1/1.domain")
			p := openPass(ctx, on, func() {
				flipReads(on, func(c *fstestutil.Call) bool {
					return reads(c) && c.Offset >= 8*blockSamples
				}, 1, 2, 3)
			}, options(roomy)...)
			Eventually(func() (map[cesium.ChannelKey]int, error) {
				return checkFiles(disk, keys...)
			}).Should(HaveEach(2))
			Consistently(func() []string { return segments(disk, oldIndex) }).
				Should(BeEmpty())
			p.close()
			Expect(errs.sent()).To(ConsistOf(
				MatchError(ContainSubstring("stays unchecked")),
			))
			Expect(olds()).To(Equal([]string{"1/1.domain"}))
		})

		It(
			"Should copy no segment of a file when a part that can name it does not read",
			func(ctx SpecContext) {
				part := cesium.WithPartSize(1)
				check(ctx, 3, part)
				_, closeDB := open(ctx, nil, part)
				Eventually(disk.Exists).WithArguments(partFile).Should(BeTrue())
				closeDB()
				// The delete puts the record of the first segment back in the head.
				db, closeDB := open(ctx, nil)
				Expect(db.DeleteTimeRange(
					ctx,
					keys,
					nil,
					stamps[0].Range(stamps[1]),
				)).To(Succeed())
				closeDB()
				// The replay of the delete reads the part, and then the pass that looks
				// for the names of each file cannot.
				unread := &unreadFS{FS: disk}
				p := openPass(
					ctx,
					unread,
					func() { unread.fail(".part") },
					options(roomy)...,
				)
				Eventually(errs.sent).Should(
					ContainElement(MatchError(cesium.ErrPartReadFailed)),
				)
				Consistently(func() []string { return segments(disk, oldIndex) }).
					Should(BeEmpty())
				p.close()
				Expect(errs.sent()).ToNot(ContainElement(
					MatchError(
						ContainSubstring("stay as they are until the next open"),
					),
				))
				Expect(olds()).To(Equal([]string{"1/1.domain"}))
			},
		)

		It("Should replace the live segments of a file with a deleted one", func(
			ctx SpecContext,
		) {
			check(ctx, 3)
			db, closeDB := open(ctx, nil)
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				stamps[0].Range(stamps[oldBound]),
			)).To(Succeed())
			held := bytesOf(ctx, db, keys)
			closeDB()
			Expect(olds()).To(Equal([]string{"1/1.domain"}))
			db, _ = open(ctx, roomy)
			Eventually(olds).Should(BeEmpty())
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
		})
	})

	It("Should keep an old data file with a block that went bad after its check, and "+
		"report it once", func(ctx SpecContext) {
		write(oldSamples)
		check(ctx, 1)
		zero(disk, "1/1.domain", 3*blockSamples*8, 8)
		_, closeDB := open(ctx, roomy)
		// Files of one size go in rising order of key.
		Eventually(olds).Should(Equal([]string{"1/1.domain"}))
		closeDB()
		Expect(errs.sent()).To(ConsistOf(MatchError(place.ErrCorrupt)))
		Expect(segments(disk, oldIndex)).To(BeEmpty())
	})

	It("Should keep an old data file whose segment failed its check", func(
		ctx SpecContext,
	) {
		write(oldSamples)
		on := fstestutil.Intercept(disk)
		p := openPass(ctx, on, func() {
			flipReads(on, readsOf("1/1.domain"), 1, 2, 3)
		}, options(roomy)...)
		Eventually(olds).Should(Equal([]string{"1/1.domain"}))
		p.close()
		Expect(errs.sent()).To(ConsistOf(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("stays unchecked")),
		)))
	})

	DescribeTable(
		"Should copy the old data files at the pace of the background work",
		func(ctx SpecContext, segments, deleted int, least, most time.Duration) {
			each := oldSamples
			if segments > 1 {
				each = oldSamples / (segments * oldBound)
			}
			writeAt(secondsTo(oldSamples), each)
			fake := timetestutil.NewClock(time.Unix(0, 0))
			db, closeDB := open(ctx, nil, cesium.WithClock(fake))
			Eventually(func() (map[cesium.ChannelKey]int, error) {
				return checkFiles(disk, keys...)
			}).Should(HaveEach(segments))
			Expect(db.DeleteTimeRange(
				ctx, keys, nil, stamp(0).Range(stamp(deleted)),
			)).To(Succeed())
			closeDB()
			// At this rate, the read of a file takes half a second, and a new file
			// counts as 4.
			_, closeDB = open(
				ctx,
				roomy,
				cesium.WithClock(fake),
				cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 20}),
			)
			var took time.Duration
			Eventually(func() ([]string, error) {
				for _, at := range fake.Deadlines() {
					// The other timer switches the log, after a day.
					if wait := at.Sub(fake.Now()); wait < time.Hour {
						fake.Advance(wait)
						took += wait
					}
				}
				return olds()
			}).Should(BeEmpty())
			Expect(took).To(And(
				BeNumerically(">=", least), BeNumerically("<", most),
			))
			closeDB()
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("one for each 4 MiB when they free nothing", 1, 0,
			4*time.Second, 6*time.Second),
		Entry("one segment for each 4 MiB when a file holds two", 2, 0,
			8*time.Second, 10*time.Second),
		Entry("with no wait for the files when they free space", 1, oldSamples/2,
			time.Duration(0), 2*time.Second),
	)

	Describe("Room on the disk", func() {
		var (
			room atomic.Int64
			// asked counts the calls of free.
			asked atomic.Int64
			free  = func() telem.Size {
				defer asked.Add(1)
				return telem.Size(room.Load())
			}
		)
		BeforeEach(func(ctx SpecContext) {
			room.Store(0)
			asked.Store(0)
			write(oldSamples)
			check(ctx, 1)
		})

		It("Should copy a file that frees nothing only when the copy fits", func(
			ctx SpecContext,
		) {
			// The copy waits for the room of a raw one, 8 blocks and their checksums,
			// since no try has shown yet that it packs.
			const size = 8 * 65_540
			room.Store(size - 1)
			_, closeDB := open(ctx, free)
			Eventually(asked.Load).Should(BeNumerically(">=", 1))
			closeDB()
			Expect(olds()).To(Equal([]string{"1/1.domain", "2/1.domain"}))
			room.Store(size)
			open(ctx, free)
			Eventually(olds).Should(BeEmpty())
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should copy the smallest file that frees nothing first", func(
			ctx SpecContext,
		) {
			// A delete of one block of eight frees too little for a copy of its own.
			db, closeDB := open(ctx, nil)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{oldData},
				nil,
				stamp(0).Range(stamp(blockSamples)),
			)).To(Succeed())
			closeDB()
			// Only the copy of seven blocks fits, and only at the first call.
			room.Store(8 * oldSamples)
			open(ctx, func() telem.Size { return telem.Size(room.Swap(0)) })
			Eventually(olds).Should(Equal([]string{"1/1.domain"}))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should copy a file with deleted samples with no room, and try the others "+
			"again once it is gone", func(ctx SpecContext) {
			db, _ := open(ctx, free)
			Eventually(asked.Load).Should(BeNumerically(">=", 1))
			before := asked.Load()
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{oldData},
				nil,
				stamp(0).Range(stamp(oldSamples/2)),
			)).To(Succeed())
			Eventually(olds).Should(Equal([]string{"1/1.domain"}))
			Eventually(asked.Load).Should(BeNumerically(">", before))
			room.Store(math.MaxInt64)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{oldData},
				nil,
				stamp(0).Range(stamp(oldSamples)),
			)).To(Succeed())
			Eventually(olds).Should(BeEmpty())
		})

		It("Should try a file again once a deleted one leaves the disk", func(
			ctx SpecContext,
		) {
			calls := fstestutil.Intercept(disk)
			db, _ := openConverted(ctx, calls, options(free)...)
			held := calls.Hold(removesIn(oldData))
			Eventually(asked.Load).Should(BeNumerically(">=", 1))
			before := asked.Load()
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{oldData},
				nil,
				stamp(0).Range(stamp(oldSamples)),
			)).To(Succeed())
			Eventually(held.Held).Should(BeClosed())
			// The pass that the delete asks for ends before the file goes.
			Eventually(asked.Load).Should(BeNumerically(">", before))
			Consistently(olds).Should(Equal([]string{"1/1.domain", "2/1.domain"}))
			room.Store(math.MaxInt64)
			held.Release()
			Eventually(olds).Should(BeEmpty())
			Expect(errs.sent()).To(BeEmpty())
		})
	})

	It("Should make no copy of a deleted clock that data still uses", func(
		ctx SpecContext,
	) {
		write(oldSamples)
		check(ctx, 1)
		db, closeDB := open(ctx, nil)
		Expect(db.Delete([]cesium.ChannelKey{oldIndex})).To(Succeed())
		closeDB()
		var created atomic.Int32
		fs := createFS{FS: disk, onCreate: func(name string) {
			if strings.HasSuffix(name, ".seg") {
				created.Add(1)
			}
		}}
		db, _ = openConverted(ctx, fs, options(roomy)...)
		Eventually(olds).Should(Equal([]string{"1/1.domain"}))
		data := []cesium.ChannelKey{oldData}
		for i := range 3 {
			// Each delete starts another pass, and frees too little for a copy.
			Expect(db.DeleteTimeRange(
				ctx, data, nil, stamp(i).Range(stamp(i+1)),
			)).To(Succeed())
			Consistently(created.Load).Should(BeEquivalentTo(1))
		}
		Expect(db.Delete(data)).To(Succeed())
		Eventually(disk.Exists).WithArguments("1").Should(BeFalse())
		Expect(errs.sent()).To(BeEmpty())
	})

	DescribeTable("Should preview the space that a delete frees", func(
		ctx SpecContext,
		end int,
		room func() telem.Size,
	) {
		// The preview cannot know what packing saves, so nothing here packs.
		noise()
		write(oldSamples)
		check(ctx, 1)
		data := []cesium.ChannelKey{oldData}
		tr := []telem.TimeRange{stamp(0).Range(stamp(end))}
		// sizeAfter returns the size of a copy of disk after the copies, and the
		// delete when del is true, and its preview.
		sizeAfter := func(del bool) (size, freed telem.Size) {
			GinkgoHelper()
			fs := copyOf()
			var hold atomic.Bool
			hold.Store(true)
			opts := options(nil)
			if room != nil {
				opts = options(func() telem.Size {
					if hold.Load() {
						return 0
					}
					return room()
				})
			}
			db, closeDB := openConverted(ctx, fs, opts...)
			freed = MustSucceed(db.PreviewDelete(ctx, data, nil, tr, nil)).Freed
			if del {
				Expect(db.DeleteTimeRange(ctx, data, nil, tr[0])).To(Succeed())
			}
			closeDB()
			hold.Store(false)
			db, closeDB = openConverted(ctx, fs, opts...)
			if room != nil {
				Eventually(oldPathsOf).WithArguments(fs).Should(BeEmpty())
			}
			size = MustSucceed(db.DiskSize(ctx))
			closeDB()
			return size, freed
		}
		whole, freed := sizeAfter(false)
		left, _ := sizeAfter(true)
		Expect(freed).To(Equal(whole - left))
	},
		Entry("of half a file that is copied", oldSamples/2, roomy),
		Entry("of a whole file that is copied", oldSamples, roomy),
		Entry("of half a file that is not copied", oldSamples/2, nil),
	)

	It("Should copy a file that keeps the name of a cut-short compaction", func(
		ctx SpecContext,
	) {
		write(oldSamples)
		held := check(ctx, 1)
		Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
		// Windows refuses the rename of a file that a reader holds.
		calls := fstestutil.Intercept(disk)
		failEach(
			calls,
			at(".domain_temp", fstestutil.OpRename),
			errors.New("injected fault of a rename"),
		)
		db, _ := openConverted(ctx, calls, options(roomy)...)
		Eventually(disk.Exists).WithArguments("2/1.domain_temp").Should(BeFalse())
		Eventually(olds).Should(BeEmpty())
		Expect(segments(disk, oldData)).To(HaveLen(1))
		Expect(bytesOf(ctx, db, keys)).To(Equal(held))
		Expect(errs.sent()).To(BeEmpty())
	})

	It(
		"Should drop the copy of a segment that a delete cuts during the copy, and copy "+
			"what is left",
		func(ctx SpecContext) {
			write(oldSamples)
			check(ctx, 1)
			on := fstestutil.Intercept(disk)
			gate := on.Hold(nth(1, readsOf("2/1.domain")))
			db, _ := openConverted(ctx, on, options(roomy)...)
			// Hold came before the open, so its own cleanup runs after the close of the
			// DB.
			DeferCleanup(gate.Release)
			Eventually(gate.Held).Should(BeClosed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{oldData},
				nil,
				stamp(0).Range(stamp(10)),
			)).To(Succeed())
			gate.Release()
			Eventually(olds).Should(BeEmpty())
			held := bytesOf(ctx, db, []cesium.ChannelKey{oldData})[oldData]
			Expect(held).To(HaveLen(8 * (oldSamples - 10)))
			Expect(segments(disk, oldData)).To(HaveLen(1))
			Expect(errs.sent()).To(BeEmpty())
		},
	)

	It(
		"Should open each crash image of a copy with every sample, and copy the rest",
		func(
			ctx SpecContext,
		) {
			write(blockSamples + 1)
			held := check(ctx, 1)
			disk.Writeback()
			im := &rewriteImages{disk: disk}
			// The values only turn the images on.
			im.expect([]float64{0})
			_, closeDB := openConverted(
				ctx,
				im.watch(),
				options(roomy)...,
			)
			Eventually(olds).Should(BeEmpty())
			im.expect()
			closeDB()
			Expect(im.err).ToNot(HaveOccurred())
			Expect(len(im.list)).To(BeNumerically(">", 20))
			gone := 0
			for i, image := range im.list {
				for _, fs := range []*fault.FS{image.strict, image.lossy} {
					By(fmt.Sprintf("image %d, lossy %v", i, fs == image.lossy))
					if len(MustSucceed(oldPathsOf(fs))) < 2 {
						gone++
					}
					db, closeDB := openConverted(ctx, fs, options(nil)...)
					Expect(bytesOf(ctx, db, keys)).To(Equal(held))
					closeDB()
					db, closeDB = openConverted(ctx, fs, options(roomy)...)
					Eventually(oldPathsOf).WithArguments(fs).Should(BeEmpty())
					Expect(bytesOf(ctx, db, keys)).To(Equal(held))
					Expect(segments(fs, oldData)).To(HaveLen(1))
					closeDB()
				}
				im.list[i] = rewriteImage{}
			}
			Expect(gone).To(BeNumerically(">", 0))
			Expect(errs.sent()).To(BeEmpty())
		},
	)

	It("Should open when the replay of a copy cannot read the part that holds the old "+
		"record, and show no sample twice once it reads", func(ctx SpecContext) {
		write(oldSamples)
		part := cesium.WithPartSize(1)
		held := check(ctx, 1, part)
		_, closeDB := open(ctx, nil, part)
		Eventually(disk.Exists).WithArguments(partFile).Should(BeTrue())
		closeDB()
		_, closeDB = open(ctx, roomy, part)
		Eventually(olds).Should(BeEmpty())
		closeDB()
		unread := &unreadFS{FS: disk}
		unread.fail(".part")
		_, closeDB = openConverted(ctx, unread, options(nil, part)...)
		closeDB()
		Expect(errs.sent()).To(SatisfyAll(
			HaveEach(MatchError(cesium.ErrPartReadFailed)),
			ContainElement(MatchError(ContainSubstring(
				"ended the record of a copied segment unread",
			))),
		))
		for range 2 {
			db, closeDB := open(ctx, nil, part)
			Expect(bytesOf(ctx, db, keys)).To(Equal(held))
			closeDB()
		}
	})

	It(
		"Should report once a part that does not read during the copies, and leave each "+
			"old data file of its channel",
		func(ctx SpecContext) {
			const files = 3
			key := oldlayout.Key{
				Channel: oldlayout.Channel{
					Name:     "time",
					Key:      oldIndex,
					IsIndex:  true,
					DataType: telem.TimestampT,
					Version:  3,
				},
				Counter:  files,
				Pointers: make([]oldlayout.Pointer, 0, files*oldBound),
				Files:    make(map[uint16][]byte, files),
			}
			stamps := secondsTo(files * oldBound)
			names := make([]string, files)
			for i := range files {
				n := uint16(i + 1)
				names[i] = fmt.Sprintf("1/%d.domain", n)
				of := stamps[i*oldBound : (i+1)*oldBound]
				key.Files[n] = telem.NewSeries(of).Data
				// A part with this many pointers is too large to load whole at the
				// open.
				for j, at := range of {
					key.Pointers = append(key.Pointers, oldlayout.Pointer{
						Start:  at,
						End:    at + 1,
						File:   n,
						Offset: uint32(8 * j),
						Size:   8,
					})
				}
			}
			Expect(oldlayout.Write(disk, key)).To(Succeed())
			part := cesium.WithPartSize(1)
			watch, logs := watchHeads()
			_, closeDB := open(ctx, nil, watch)
			Eventually(func() int {
				return logs.logs.FilterMessage(roundDone).Len()
			}).Should(BeNumerically(">", 0))
			closeDB()
			Expect(checkFiles(disk, oldIndex)).To(HaveEach(files))
			// An open with a smaller part size switches the log, which leaves no entry
			// whose replay loads the records of the channel.
			watch, logs = watchHeads()
			_, closeDB = open(ctx, nil, part, watch)
			Eventually(logs.count).Should(BeNumerically(">", 0))
			closeDB()
			unread := &unreadFS{FS: disk}
			asked := 0
			// A pass asks for the room right before a copy. The signal of the checks
			// starts the second pass, so no signal ends that one between two files.
			room := func() telem.Size {
				if asked++; asked == 1 {
					return 0
				}
				unread.fail(".part")
				return math.MaxInt64
			}
			_, closeDB = openConverted(ctx, unread, options(room, part)...)
			Eventually(errs.sent).ShouldNot(BeEmpty())
			Consistently(errs.sent).Should(ConsistOf(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				MatchError(ContainSubstring(
					"the old data files of channel 1 stay as they are until the next open",
				)),
			)))
			closeDB()
			Expect(olds()).To(Equal(names))
		},
	)

	It("Should log an old data file that no record names", func(ctx SpecContext) {
		write(oldSamples)
		check(ctx, 1)
		_, closeDB := open(ctx, roomy)
		Eventually(olds).Should(BeEmpty())
		closeDB()
		put := func(name string, size int) {
			GinkgoHelper()
			f := MustSucceed(disk.Open(name, os.O_CREATE|os.O_RDWR))
			MustSucceed(f.WriteAt(make([]byte, size), 0))
			Expect(f.Close()).To(Succeed())
		}
		put("1/7.domain", 5)
		put("1/8.domain", 0)
		const message = "an old data file that no record names stays on the disk"
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		// sweep opens disk and closes it once the open went through each directory, in
		// rising order of key.
		sweep := func(room func() telem.Size) {
			GinkgoHelper()
			last := "2/00000000000fffff.seg"
			put(last, 1)
			_, closeDB := open(ctx, room, cesium.WithInstrumentation(ins))
			Eventually(disk.Exists).WithArguments(last).Should(BeFalse())
			closeDB()
		}
		sweep(nil)
		Expect(counted(logs, message)()).To(BeZero())
		sweep(roomy)
		Expect(logs.FilterMessage(message).All()).To(ConsistOf(
			WithTransform(
				func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
				Equal(map[string]any{"file": "1/7.domain", "size": int64(5)}),
			),
		))
		Expect(olds()).To(Equal([]string{"1/7.domain"}))
	})
})
