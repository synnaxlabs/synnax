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
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var (
	errPartRead = errors.New("part read failed")
	errPartOpen = errors.New("part open failed")
)

// unreadFS fails each read of a file whose name ends with failing, unless that is
// empty.
type unreadFS struct {
	fs.FS
	mu      sync.Mutex
	failing string
	// left is the count of reads that still fail, or zero when each read fails.
	left int
	// opening names the file whose next opens fail, and opens counts them.
	opening string
	opens   int
}

func (f *unreadFS) Sub(name string) (fs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *unreadFS) Open(name string, flag int) (fs.File, error) {
	f.mu.Lock()
	fails := f.opens > 0 && strings.HasSuffix(name, f.opening)
	if fails {
		f.opens--
	}
	f.mu.Unlock()
	if fails {
		return nil, errPartOpen
	}
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".part") {
		return file, err
	}
	return &unreadFile{File: file, fs: f, name: name}, nil
}

func (f *unreadFS) fail(failing string) { f.failReads(failing, 0) }

// failReads fails the next n reads of a file whose name ends with failing, or each one
// when n is zero.
func (f *unreadFS) failReads(failing string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing, f.left = failing, n
}

// failOpens fails the next n opens of a file whose name ends with opening.
func (f *unreadFS) failOpens(opening string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opening, f.opens = opening, n
}

// opensLeft returns the count of opens that still fail.
func (f *unreadFS) opensLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

// readsLeft returns the count of reads that still fail.
func (f *unreadFS) readsLeft() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.left
}

type unreadFile struct {
	fs.File
	fs   *unreadFS
	name string
}

func (f *unreadFile) ReadAt(p []byte, off int64) (int, error) {
	f.fs.mu.Lock()
	fails := f.fs.failing != "" && strings.HasSuffix(f.name, f.fs.failing)
	if fails && f.fs.left > 0 {
		if f.fs.left--; f.fs.left == 0 {
			f.fs.failing = ""
		}
	}
	f.fs.mu.Unlock()
	if fails {
		return 0, errPartRead
	}
	return f.File.ReadAt(p, off)
}

// A partRoot is a root whose index 1 and data channel 2 hold the samples at 10, 11, and
// 12 s, and whose index 3 holds one sample far ahead, all in part 1.
type partRoot struct {
	*unreadFS
	clock *timetestutil.Clock
	// watch makes each open of the database log to taken.
	watch cesium.Option
	taken *heads
	db    *cesium.DB
	stop  func()
	// filled counts the samples that switchLog wrote to channel 100.
	filled int64
	mu     sync.Mutex
	failed []error
}

// partFile is the file name of the part of a partRoot.
const partFile = "0000000000000001.part"

// partChannels are the channels that a partRoot writes: index 1 with data channel 2 on
// it, index 3, and index 100 for switchLog.
var partChannels = append(
	withIndex(1, 2, telem.Int64T),
	testutil.Channel{Key: 3, IsIndex: true, DataType: telem.TimestampT},
	testutil.Channel{Key: 100, IsIndex: true, DataType: telem.TimestampT},
)

func createPartRoot(ctx context.Context) *partRoot {
	GinkgoHelper()
	r := &partRoot{
		unreadFS: &unreadFS{FS: fs.NewMem()},
		clock: timetestutil.NewClock(
			time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		),
	}
	r.watch, r.taken = watchHeads()
	r.open(ctx)
	DeferCleanup(func(ctx SpecContext) { r.close(ctx) })
	Expect(r.write(ctx, 10, 11, 12)).To(Succeed())
	Expect(write(ctx, r.db, 1_000_000*telem.SecondTS, telem.UnaryFrame(
		cesium.ChannelKey(3),
		telem.NewSeriesSecondsTSV(1_000_000),
	), partChannels...)).To(Succeed())
	switchTwice(r.clock, r.taken)
	Expect(r.Exists(partFile)).To(BeTrue())
	return r
}

// tryOpen opens the database of r, and does not run it.
func (r *partRoot) tryOpen(ctx context.Context) (*cesium.DB, error) {
	return cesium.Open(
		ctx,
		"",
		cesium.WithFS(r.unreadFS), heldIdentity(r.unreadFS),
		cesium.WithPointerLog(),
		cesium.WithClock(r.clock),
		r.watch,
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithPartSize(telem.Byte),
		cesium.WithErrorHandler(func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.failed = append(r.failed, err)
		}),
	)
}

func (r *partRoot) open(ctx context.Context) {
	GinkgoHelper()
	r.db = MustSucceed(r.tryOpen(ctx))
	r.stop = StartRun(r.db.Run)
	awaitSwitchArmed(r.clock)
}

// close closes the database of r, unless it is closed.
func (r *partRoot) close(ctx context.Context) {
	GinkgoHelper()
	if r.db == nil {
		return
	}
	r.stop()
	Expect(r.db.Close(ctx)).To(Succeed())
	r.db = nil
}

func (r *partRoot) reopen(ctx context.Context) {
	GinkgoHelper()
	r.close(ctx)
	r.open(ctx)
}

// write writes a sample to channels 1 and 2 at each of seconds, with the value of its
// second.
func (r *partRoot) write(ctx context.Context, seconds ...int64) error {
	stamps := make([]telem.TimeStamp, len(seconds))
	for i, s := range seconds {
		stamps[i] = telem.TimeStamp(s) * telem.SecondTS
	}
	return write(ctx, r.db, stamps[0], telem.MultiFrame(
		[]cesium.ChannelKey{1, 2},
		[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(seconds)},
	), partChannels...)
}

// delete deletes the samples of channels 1 and 2 from second start to before end.
func (r *partRoot) delete(ctx context.Context, start, end telem.TimeStamp) error {
	return r.db.DeleteTimeRange(
		ctx,
		[]cesium.ChannelKey{1, 2},
		nil,
		(start * telem.SecondTS).Range(end*telem.SecondTS),
	)
}

// read returns the samples of channel 2, which hold their second.
func (r *partRoot) read(ctx context.Context) ([]int64, error) {
	fr, err := r.db.Read(ctx, telem.TimeRangeMax, 1, 2)
	if err != nil {
		return nil, err
	}
	var values, stamps []int64
	for _, s := range fr.Get(2).Series {
		values = append(values, s.Unmarshal[int64]()...)
	}
	for _, s := range fr.Get(1).Series {
		for _, t := range s.Unmarshal[telem.TimeStamp]() {
			stamps = append(stamps, int64(t/telem.SecondTS))
		}
	}
	if !slices.Equal(values, stamps) {
		return nil, errors.Newf("values %v do not match stamps %v", values, stamps)
	}
	return values, nil
}

// switchLog moves the clock past the age of a log until a new head reads whole. An
// empty log does not switch, so switchLog first writes a sample to channel 100. A
// switch that the open or an earlier call asked for waits for that sample, so switchLog
// waits for two.
func (r *partRoot) switchLog(ctx context.Context) {
	GinkgoHelper()
	for range 2 {
		last := waitNewest(r.FS)
		r.filled++
		Expect(write(
			ctx,
			r.db,
			telem.TimeStamp(r.filled)*telem.SecondTS,
			telem.UnaryFrame(
				cesium.ChannelKey(100),
				telem.NewSeriesSecondsTSV(telem.TimeStamp(r.filled)),
			),
			partChannels...,
		)).To(Succeed())
		// The log can start its age after the head is in the root.
		Eventually(func() uint64 {
			r.clock.Advance(25 * time.Hour)
			return waitNewest(r.FS)
		}).Should(BeNumerically(">", last))
	}
}

// size returns the bytes of the samples of r, less those that switchLog wrote.
func (r *partRoot) size() telem.Size {
	return r.db.Metrics().DiskSize - 8*telem.Size(r.filled)
}

// kill opens r again on a copy of its files, as a process that died leaves them.
func (r *partRoot) kill(ctx context.Context) {
	GinkgoHelper()
	var image fs.FS
	// The copy fails when the database removes a file that it listed.
	Eventually(func() error {
		image = fs.NewMem()
		return fs.CopyDir(r.FS, image, "")
	}).Should(Succeed())
	time.Sleep(100 * time.Millisecond)
	later := fs.NewMem()
	copied := fs.CopyDir(r.FS, later, "")
	r.close(ctx)
	r.unreadFS = &unreadFS{FS: image}
	r.open(ctx)
	if len(r.failures()) == 0 {
		return
	}
	for _, err := range r.failures() {
		println("PROBE failure " + err.Error())
	}
	println("PROBE later copy", copied == nil)
	for _, dir := range []string{"", "1", "2", "3", "100"} {
		seen := map[string]bool{}
		for _, side := range []fs.FS{image, later} {
			infos, err := side.List(dir)
			if err != nil {
				continue
			}
			for _, info := range infos {
				name := info.Name()
				if dir != "" {
					name = dir + "/" + name
				}
				if info.IsDir() || seen[name] {
					continue
				}
				seen[name] = true
				a, errA := probeBytes(image, name)
				b, errB := probeBytes(later, name)
				at := 0
				for at < min(len(a), len(b)) && a[at] == b[at] {
					at++
				}
				same := errA == nil && errB == nil && string(a) == string(b)
				println("PROBE file", name, len(a), len(b), "same", same, "from", at)
			}
		}
	}
}

func probeBytes(f fs.FS, name string) ([]byte, error) {
	h, err := f.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	info, err := h.Stat()
	if err != nil {
		return nil, err
	}
	b := make([]byte, info.Size())
	if len(b) > 0 {
		_, err = h.ReadAt(b, 0)
	}
	return b, errors.Join(err, h.Close())
}

func (r *partRoot) failures() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.failed)
}

// segments returns the files of dirs, the directories of channels.
func (r *partRoot) segments(dirs ...string) []string {
	GinkgoHelper()
	var names []string
	for _, dir := range dirs {
		for _, info := range MustSucceed(r.List(dir)) {
			names = append(names, dir+"/"+info.Name())
		}
	}
	return names
}

var _ = Describe("Forgotten segments", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })

	It("Should read whole after a reopen and after later switches", func(
		ctx SpecContext,
	) {
		files := r.segments("1", "2", "3")
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		r.reopen(ctx)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		r.switchLog(ctx)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		Expect(r.segments("1", "2", "3")).To(Equal(files))
	})

	It("Should lose the samples of a delete, before and after a switch and a reopen",
		func(ctx SpecContext) {
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			r.switchLog(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
			Expect(r.delete(ctx, 0, 100)).To(Succeed())
			Expect(r.read(ctx)).To(BeEmpty())
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(BeEmpty())
		})

	It(
		"Should replay two deletes, and a write between them, over a record that only a "+
			"part holds, after the process was killed",
		func(ctx SpecContext) {
			Expect(r.write(ctx, 20, 21, 22, 23, 24)).To(Succeed())
			r.switchLog(ctx)
			r.fail(".part")
			whole := (20 * telem.SecondTS).Range(25 * telem.SecondTS)
			if fr, err := r.db.Read(ctx, whole, 2); err != nil {
				Expect(err).To(MatchError(errPartRead))
				println("PROBE fault")
			} else {
				var got []int64
				for _, series := range fr.Get(2).Series {
					got = append(got, series.Unmarshal[int64]()...)
				}
				println("PROBE noerror " + fmt.Sprint(got))
			}
			r.fail("")
			Expect(r.delete(ctx, 22, 23)).To(Succeed())
			Expect(r.write(ctx, 22)).To(Succeed())
			Expect(r.delete(ctx, 21, 24)).To(Succeed())
			left := []int64{10, 11, 12, 20, 24}
			Expect(r.read(ctx)).To(Equal(left))
			size := r.size()
			r.kill(ctx)
			Expect(r.read(ctx)).To(Equal(left))
			Expect(r.size()).To(Equal(size))
			for _, second := range []int64{20, 24} {
				Expect(r.write(ctx, second)).To(MatchError(domain.ErrWriteConflict))
			}
			Expect(r.write(ctx, 21, 22, 23)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 20, 21, 22, 23, 24}))
			Expect(r.failures()).To(BeEmpty())
		},
	)

	DescribeTable(
		"Should refuse a write over the samples that stay, and take one in a gap",
		func(ctx SpecContext, between func(context.Context)) {
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			between(ctx)
			for _, second := range []int64{10, 12} {
				Expect(r.write(ctx, second)).To(MatchError(domain.ErrWriteConflict))
			}
			Expect(r.write(ctx, 11)).To(Succeed())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		},
		Entry("at once", func(context.Context) {}),
		Entry("after a switch", func(ctx context.Context) { r.switchLog(ctx) }),
		Entry("after a reopen", func(ctx context.Context) { r.reopen(ctx) }),
		Entry("after a switch and a reopen", func(ctx context.Context) {
			r.switchLog(ctx)
			r.reopen(ctx)
		}),
	)

	DescribeTable(
		"Should read no part for a write after the last sample of its channels, also "+
			"when another channel of the part ends far ahead",
		func(
			ctx SpecContext,
			before func(context.Context),
			kept []int64,
			second int64,
		) {
			before(ctx)
			r.fail(".part")
			Expect(r.write(ctx, second)).To(Succeed())
			r.fail("")
			Expect(r.read(ctx)).To(Equal(append(kept, second)))
		},
		Entry("at once", func(context.Context) {}, []int64{10, 11, 12}, int64(13)),
		Entry(
			"after a reopen",
			func(ctx context.Context) { r.reopen(ctx) },
			[]int64{10, 11, 12},
			int64(13),
		),
		Entry(
			"after a delete of the last sample",
			func(ctx context.Context) { Expect(r.delete(ctx, 12, 13)).To(Succeed()) },
			[]int64{10, 11},
			int64(12),
		),
		Entry(
			"after a delete of the last sample, a switch, and a reopen",
			func(ctx context.Context) {
				Expect(r.delete(ctx, 12, 13)).To(Succeed())
				r.switchLog(ctx)
				r.reopen(ctx)
			},
			[]int64{10, 11},
			int64(12),
		),
	)

	It("Should refuse a delete of stamps that samples in the part use, also after a "+
		"reopen, and take it once the samples are gone", func(ctx SpecContext) {
		second := (11 * telem.SecondTS).Range(12 * telem.SecondTS)
		deleteStamp := func() error {
			return r.db.DeleteTimeRange(ctx, []cesium.ChannelKey{1}, nil, second)
		}
		refused := MatchError(ContainSubstring("channel <2>: depends on the index"))
		Expect(deleteStamp()).To(refused)
		r.reopen(ctx)
		Expect(deleteStamp()).To(refused)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
		Expect(
			r.db.DeleteTimeRange(ctx, []cesium.ChannelKey{2}, nil, second),
		).To(Succeed())
		Expect(deleteStamp()).To(Succeed())
		Expect(r.read(ctx)).To(Equal([]int64{10, 12}))
	})

	DescribeTable(
		"Should report no change of the history for new data before the start of a "+
			"delete far ahead",
		func(ctx SpecContext, then func(ctx context.Context)) {
			Expect(r.write(ctx, 100)).To(Succeed())
			r.switchLog(ctx)
			Expect(r.delete(ctx, 50, 101)).To(Succeed())
			then(ctx)
			changes := observeHistory(r.db)
			Expect(r.write(ctx, 13)).To(Succeed())
			Expect(changes).To(BeEmpty())
			Expect(r.write(ctx, 5)).To(Succeed())
			Expect(changes).To(HaveLen(2))
			Expect(r.read(ctx)).To(Equal([]int64{5, 10, 11, 12, 13}))
		},
		Entry("at once", func(context.Context) {}),
		Entry("after a switch", func(ctx context.Context) { r.switchLog(ctx) }),
		Entry("after a switch and a reopen", func(ctx context.Context) {
			r.switchLog(ctx)
			r.reopen(ctx)
		}),
	)

	It("Should remove the directory of a deleted channel while an idle read of it "+
		"stays open, and fail the next call of the read", func(ctx SpecContext) {
		iter := MustSucceed(r.db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{2},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		deleteKeys(r.db, 2)
		Eventually(func() (bool, error) { return r.Exists("2") }).Should(BeFalse())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})

	It("Should count their bytes after a switch, a reopen, and a delete", func(
		ctx SpecContext,
	) {
		// Seven samples of 8 B: three of each of channels 1 and 2, and one of channel
		// 3.
		Expect(r.size()).To(Equal(telem.Size(56)))
		r.reopen(ctx)
		Expect(r.size()).To(Equal(telem.Size(56)))
		r.switchLog(ctx)
		Expect(r.size()).To(Equal(telem.Size(56)))
		Expect(r.delete(ctx, 11, 12)).To(Succeed())
		Expect(r.size()).To(Equal(telem.Size(40)))
		r.switchLog(ctx)
		Expect(r.size()).To(Equal(telem.Size(40)))
		r.reopen(ctx)
		Expect(r.size()).To(Equal(telem.Size(40)))
	})

	It("Should place the samples of a later channel on their stamps", func(
		ctx SpecContext,
	) {
		chs := withIndex(1, 4, telem.Int64T)
		late := telem.UnaryFrame(cesium.ChannelKey(4), telem.NewSeriesV[int64](1, 2))
		Expect(write(ctx, r.db, 11*telem.SecondTS, late, chs...)).To(Succeed())
		fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, 1, 4))
		Expect(fr.Get(4).Series).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(write(ctx, r.db, 13*telem.SecondTS, late, chs...)).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("channel <4>: count 2:")),
		))
		Expect(r.failures()).To(BeEmpty())
		after := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, 1, 4))
		Expect(after.Get(4).Series).To(Equal(fr.Get(4).Series))
	})

	It("Should report a history change for a write before them, and none for one "+
		"after them", func(ctx SpecContext) {
		changes := make(chan cesium.HistoryChange, 10)
		DeferCleanup(r.db.OnHistoryChange(
			func(_ context.Context, c cesium.HistoryChange) { changes <- c },
		))
		Expect(r.write(ctx, 13)).To(Succeed())
		Consistently(changes).ShouldNot(Receive())
		Expect(r.write(ctx, 5)).To(Succeed())
		Eventually(changes).Should(Receive(HaveField("Key", BeEquivalentTo(1))))
		Eventually(changes).Should(Receive(HaveField("Key", BeEquivalentTo(2))))
	})

	It("Should keep the files of a deleted clock and of its only user, a channel "+
		"whose records a part holds, until a delete of the user",
		func(ctx SpecContext) {
			r.close(ctx)
			files := r.segments("1", "2")
			r.open(ctx)
			Expect(r.failures()).To(BeEmpty())
			// The removal takes the keys in order, so it left key 1 before key 3 goes.
			Expect(r.db.Delete([]cesium.ChannelKey{1, 3})).To(Succeed())
			Eventually(r.Exists).WithArguments("3").Should(BeFalse())
			Expect(r.segments("1", "2")).To(Equal(files))
			Expect(r.db.Delete([]cesium.ChannelKey{2})).To(Succeed())
			Eventually(r.Exists).WithArguments("2").Should(BeFalse())
			Eventually(r.Exists).WithArguments("1").Should(BeFalse())
		})
})

var _ = Describe("Unread parts", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })
	// readError matches the error of a read of part 1.
	readError := func(cause types.GomegaMatcher) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrPartReadFailed),
			MatchError(ContainSubstring(partFile)),
			cause,
		)
	}
	// lost matches the cause of an error for a part whose bytes are gone.
	lost := func(message string) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring(message)),
		)
	}
	// take removes the file of the part, and returns its bytes.
	take := func() []byte {
		GinkgoHelper()
		f := MustSucceed(r.Open(partFile, os.O_RDONLY))
		b := make([]byte, MustSucceed(f.Stat()).Size())
		MustSucceed(f.ReadAt(b, 0))
		Expect(f.Close()).To(Succeed())
		Expect(r.Remove(partFile)).To(Succeed())
		return b
	}
	put := func(b []byte) {
		GinkgoHelper()
		f := MustSucceed(r.Open(partFile, os.O_CREATE|os.O_RDWR))
		if len(b) > 0 {
			MustSucceed(f.WriteAt(b, 0))
		}
		Expect(f.Close()).To(Succeed())
	}
	// Each entry damages the part, and returns a function that heals it.
	entries := []TableEntry{
		Entry("the disk fails each read of it, which is no corruption", func() func() {
			r.fail(".part")
			return func() { r.fail("") }
		}, SatisfyAll(
			MatchError(errPartRead),
			Not(MatchError(place.ErrCorrupt)),
		)),
		Entry("its file is missing", func() func() {
			b := take()
			return func() { put(b) }
		}, lost("is missing")),
		Entry("its file is empty", func() func() {
			b := take()
			put(nil)
			return func() { put(b) }
		}, lost("file of 0 bytes has no header sector")),
		Entry("its file holds only zeros", func() func() {
			b := take()
			put(make([]byte, len(b)))
			return func() { put(b) }
		}, lost("header sector fails its check")),
		Entry("its file lacks its last byte", func() func() {
			b := take()
			put(b[:len(b)-1])
			return func() { put(b) }
		}, lost("bytes, but its header says")),
	}

	DescribeTable(
		"Should open, take writes, and keep every file, and read the samples again "+
			"once the part reads",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			files := r.segments("1", "2", "3")
			r.close(ctx)
			heal := damage()
			r.open(ctx)
			Eventually(r.failures).Should(ContainElement(readError(cause)))
			Expect(r.write(ctx, 20)).To(Succeed())
			Expect(r.read(ctx)).Error().To(readError(cause))
			Expect(r.delete(ctx, 11, 12)).To(readError(cause))
			Expect(r.write(ctx, 11)).To(readError(cause))
			r.switchLog(ctx)
			Expect(r.write(ctx, 21)).To(Succeed())
			Expect(r.segments("1", "2", "3")).To(ContainElements(files))
			// A disk that fails each read of a part also fails the part of the switch.
			Expect(r.failures()).To(HaveEach(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				cause,
			)))
			heal()
			r.switchLog(ctx)
			failed := len(r.failures())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 20, 21}))
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12, 20, 21}))
			Expect(r.failures()).To(HaveLen(failed))
		},
		entries,
	)

	DescribeTable(
		"Should list each key, and send the error of the part to the error handler",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			r.close(ctx)
			heal := damage()
			r.open(ctx)
			Eventually(r.failures).Should(ContainElement(readError(cause)))
			failed := len(r.failures())
			Expect(r.db.Keys()).To(ContainElements(
				HaveField("Key", cesium.ChannelKey(1)),
				HaveField("Key", cesium.ChannelKey(2)),
			))
			Expect(r.failures()[failed:]).To(SatisfyAll(
				Not(BeEmpty()),
				HaveEach(SatisfyAll(
					readError(cause),
					MatchError(ContainSubstring("clocks of channel")),
				)),
			))
			heal()
		},
		entries,
	)

	DescribeTable(
		"Should refuse an open whose log holds a delete of samples in the part, and "+
			"pass once the part reads",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			Expect(r.write(ctx, 20)).To(Succeed())
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			r.close(ctx)
			heal := damage()
			Expect(r.tryOpen(ctx)).Error().To(readError(cause))
			heal()
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12, 20}))
		},
		entries,
	)

	It("Should take a write before the samples of the part, and report it as a change "+
		"of the history", func(ctx SpecContext) {
		r.close(ctx)
		r.fail(partFile)
		r.open(ctx)
		cause := readError(MatchError(errPartRead))
		Eventually(r.failures).Should(ContainElement(cause))
		failed := len(r.failures())
		changes := observeHistory(r.db)
		Expect(r.write(ctx, 5)).To(Succeed())
		Expect(r.failures()[failed:]).To(ContainElement(cause))
		var first, second cesium.HistoryChange
		Eventually(changes).Should(Receive(&first))
		Eventually(changes).Should(Receive(&second))
		start := 5 * telem.SecondTS
		Expect([]cesium.HistoryChange{first, second}).To(ConsistOf(
			historyChange(1, start, start+1),
			historyChange(2, start, start+1),
		))
		r.fail("")
		Expect(r.read(ctx)).To(Equal([]int64{5, 10, 11, 12}))
	})

	It(
		"Should write and delete the samples of a channel whose part range starts "+
			"with a part that no switch could read, and fail its reads until the part "+
			"reads",
		func(ctx SpecContext) {
			// inHead returns the channel of key in the newest head that reads whole.
			inHead := func(key uint32) *state.Channel {
				GinkgoHelper()
				_, s := MustSucceed2(checkpoint.Read(r.FS, waitNewest(r.FS)))
				i := slices.IndexFunc(
					s.Channels,
					func(ch *state.Channel) bool { return ch.Key == key },
				)
				Expect(i).To(BeNumerically(">=", 0))
				return s.Channels[i]
			}
			// partAfter switches until a part past after holds a sample of key. A head
			// of switchLog can come from a switch that an earlier call asked for.
			partAfter := func(key uint32, after uint64) {
				GinkgoHelper()
				for range 3 {
					r.switchLog(ctx)
					if inHead(key).Newest > after {
						return
					}
				}
				Fail("no part holds the newest sample of the key")
			}
			// The first part with a sample of switchLog holds none of channel 1.
			partAfter(100, 0)
			bad := inHead(100).Oldest
			Expect(r.write(ctx, 20)).To(Succeed())
			partAfter(1, bad)
			Expect(bad).To(BeNumerically(">", inHead(1).Oldest))
			r.close(ctx)
			r.fail(checkpoint.PartName(bad))
			r.open(ctx)
			Expect(r.delete(ctx, 10, 13)).To(Succeed())
			r.switchLog(ctx)
			Expect(inHead(1).Oldest).To(Equal(bad))
			r.reopen(ctx)
			Expect(r.read(ctx)).Error().To(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				MatchError(ContainSubstring(checkpoint.PartName(bad))),
			))
			Expect(r.write(ctx, 11)).To(Succeed())
			Expect(r.delete(ctx, 20, 21)).To(Succeed())
			r.fail("")
			Expect(r.read(ctx)).To(Equal([]int64{11}))
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{11}))
		},
	)
})

var _ = Describe("Repair of a part that does not read", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })
	repair := func(
		ctx context.Context,
		confirm func(cesium.Report) bool,
	) (cesium.Report, error) {
		return cesium.Repair(
			ctx,
			"",
			confirm,
			cesium.WithFS(r.unreadFS), heldIdentity(r.unreadFS),
			cesium.WithPointerLog(),
			cesium.WithClock(r.clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		)
	}
	// segs returns the segment files of channels 1, 2, and 3.
	segs := func() []string {
		GinkgoHelper()
		return slices.DeleteFunc(r.segments("1", "2", "3"), func(name string) bool {
			return !strings.Contains(name, ".seg")
		})
	}

	DescribeTable(
		"Should list the files of the part and the read error before it asks, write "+
			"nothing when declined, and once confirmed delete no file and open with "+
			"every sample that the part does not hold, no deleted sample, and no status",
		func(ctx SpecContext, damage func(), reason string, damaged []string) {
			Expect(r.write(ctx, 20, 21)).To(Succeed())
			// The delete cuts a segment that the part holds and one that it does not.
			Expect(r.delete(ctx, 11, 21)).To(Succeed())
			before := segs()
			r.close(ctx)
			damage()
			Expect(r.tryOpen(ctx)).Error().To(MatchError(cesium.ErrPartReadFailed))
			files := snapshotFS(r.FS)
			var listed cesium.Report
			rep := MustSucceed(repair(ctx, func(rep cesium.Report) bool {
				listed = rep
				return false
			}))
			Expect(rep.Repaired).To(BeFalse())
			Expect(snapshotFS(r.FS)).To(Equal(files))
			Expect(listed.BadParts).To(ConsistOf(SatisfyAll(
				HaveField("ID", uint64(1)),
				HaveField("Reason", ContainSubstring(reason)),
			)))
			Expect(listed.BadFrames).To(BeEmpty())
			// The part holds the sealed segments of channels 1, 2, and 3.
			Expect(listed.Unrecovered).To(ContainElements(
				HaveField("Key", cesium.ChannelKey(1)),
				HaveField("Key", cesium.ChannelKey(2)),
				HaveField("Key", cesium.ChannelKey(3)),
			))
			rep = MustSucceed(repair(ctx, func(cesium.Report) bool { return true }))
			Expect(rep.Repaired).To(BeTrue())
			name := ""
			if len(damaged) > 0 {
				name = damaged[0] + ".damaged"
			}
			Expect(rep.BadParts).To(ConsistOf(HaveField("Name", name)))
			Expect(rep.Unrecovered).To(HaveLen(len(listed.Unrecovered)))
			for _, f := range rep.Unrecovered {
				Expect(f.Name).To(HaveSuffix(".unrecovered"))
				Expect(r.Exists(f.Name)).To(BeTrue())
			}
			// No telemetry file is gone: each one keeps its name or is set aside.
			after := strings.Join(segs(), "\n")
			for _, name := range before {
				Expect(after).To(ContainSubstring(name))
			}
			// The file of the part keeps its bytes under its new name, also after the
			// orphan pass of each later open.
			kept := func() {
				GinkgoHelper()
				root := snapshotFS(r.FS)
				for _, name := range damaged {
					Expect(root).To(HaveKeyWithValue(name+".damaged", files[name]))
				}
			}
			kept()
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{21}))
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{21}))
			Expect(r.failures()).To(BeEmpty())
			kept()
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(HaveField("Repaired", BeFalse()))
		},
		Entry(
			"the disk fails each read of it",
			func() { r.fail(partFile) },
			errPartRead.Error(),
			[]string{partFile},
		),
		Entry(
			"its file is missing",
			func() { Expect(r.Remove(partFile)).To(Succeed()) },
			"part 1 is missing",
			nil,
		),
	)

	It("Should not list a part whose first read fails and whose second read passes",
		func(ctx SpecContext) {
			r.close(ctx)
			r.failReads(partFile, 1)
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(SatisfyAll(
				HaveField("BadParts", BeEmpty()),
				HaveField("Repaired", BeFalse()),
			))
			Expect(r.readsLeft()).To(BeZero())
			r.failReads(partFile, 1)
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
			Expect(r.readsLeft()).To(BeZero())
			Expect(r.failures()).To(BeEmpty())
		},
	)

	It("Should not list a part whose first open fails and whose second open passes",
		func(ctx SpecContext) {
			r.close(ctx)
			r.failOpens(partFile, 1)
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(SatisfyAll(
				HaveField("BadParts", BeEmpty()),
				HaveField("Repaired", BeFalse()),
			))
			Expect(r.opensLeft()).To(BeZero())
		},
	)

	DescribeTable("Should set aside a part with the error as the reason when",
		func(ctx SpecContext, fail func(), left func() int, reason error) {
			r.close(ctx)
			files := snapshotFS(r.FS)
			fail()
			rep := MustSucceed(repair(ctx, func(cesium.Report) bool { return true }))
			Expect(left()).To(BeZero())
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadParts).To(ConsistOf(SatisfyAll(
				HaveField("ID", uint64(1)),
				HaveField("Name", partFile+".damaged"),
				HaveField("Reason", ContainSubstring(reason.Error())),
			)))
			Expect(snapshotFS(r.FS)).To(
				HaveKeyWithValue(partFile+".damaged", files[partFile]),
			)
		},
		Entry(
			"its first two opens fail",
			func() { r.failOpens(partFile, 2) },
			func() int { return r.opensLeft() },
			errPartOpen,
		),
		Entry(
			"its first two reads fail",
			func() { r.failReads(partFile, 2) },
			func() int { return r.readsLeft() },
			errPartRead,
		),
	)
})
