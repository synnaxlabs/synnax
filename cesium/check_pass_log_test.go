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
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The keys and the sample count of the old root that writePassRoot writes.
const (
	passIdx cesium.ChannelKey = 1
	passI32 cesium.ChannelKey = 2
	passStr cesium.ChannelKey = 3
	passN                     = 40
)

// The logs of the check pass that the specs wait on.
const (
	roundDone   = "finished a round of the check pass"
	staleCheck  = "dropped the check of a segment that changed during its pass"
	failedRead  = "segment failed its block reads and stays unchecked"
	riseCut     = "cut the samples of a converted segment whose stamps do not rise"
	heldCut     = "a claim holds a cut of the check pass"
	failedCheck = "check of a segment failed"
)

// passSamples are the samples of each key of the old root that writePassRoot writes.
type passSamples struct {
	stamps []telem.TimeStamp
	ints   []int32
	strs   []string
}

// writePassRoot writes passN samples of an index, an int32 key, and a string key timed
// by it to disk on the old layout, in files of 48 bytes, so that each key rolls over at
// its own commits. Sample i has the stamp i + 1 seconds, the int32 i + 1, and a string
// of i % 7 + 1 bytes. The channels are durable, but the old layout never syncs its
// data, so a crash can lose any sample before disk.Writeback.
func writePassRoot(ctx context.Context, disk *fault.FS) passSamples {
	GinkgoHelper()
	db := openDBOnFS(ctx, disk, cesium.WithFileSizeCap(48*telem.Byte))
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: passIdx, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: passI32, Index: passIdx, DataType: telem.Int32T},
		cesium.Channel{Key: passStr, Index: passIdx, DataType: telem.StringT},
	)).To(Succeed())
	disk.Writeback()
	o := passSamples{
		stamps: make([]telem.TimeStamp, passN),
		ints:   make([]int32, passN),
		strs:   make([]string, passN),
	}
	for i := range passN {
		o.stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		o.ints[i] = int32(i + 1)
		o.strs[i] = strings.Repeat("x", i%7+1)
	}
	keys := []cesium.ChannelKey{passIdx, passI32, passStr}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    passIdx,
		Start:    o.stamps[0],
	}))
	for c := 0; c < passN; c += 5 {
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(o.stamps[c : c+5]),
			telem.NewSeries(o.ints[c : c+5]),
			telem.NewSeries(o.strs[c : c+5]),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
	Expect(db.Close(ctx)).To(Succeed())
	return o
}

// without returns the bytes of each key of o without its samples from from to below
// to.
func (o passSamples) without(from, to int) map[cesium.ChannelKey][]byte {
	return map[cesium.ChannelKey][]byte{
		passIdx: telem.NewSeries(slices.Concat(o.stamps[:from], o.stamps[to:])).Data,
		passI32: telem.NewSeries(slices.Concat(o.ints[:from], o.ints[to:])).Data,
		passStr: telem.NewSeries(slices.Concat(o.strs[:from], o.strs[to:])).Data,
	}
}

// indexPointer is a pointer of an old index.domain file.
type indexPointer struct {
	start        telem.TimeStamp
	file         uint16
	offset, size int64
}

// indexPointers returns the pointers of the index.domain file of key, in rising order
// of start.
func indexPointers(fs xfs.FS, key cesium.ChannelKey) []indexPointer {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, fmt.Sprintf("%d/index.domain", key)))
	ptrs := make([]indexPointer, 0, len(b)/26)
	for i := 0; i+26 <= len(b); i += 26 {
		ptrs = append(ptrs, indexPointer{
			start:  telem.TimeStamp(binary.LittleEndian.Uint64(b[i:])),
			file:   binary.LittleEndian.Uint16(b[i+16:]),
			offset: int64(binary.LittleEndian.Uint32(b[i+18:])),
			size:   int64(binary.LittleEndian.Uint32(b[i+22:])),
		})
	}
	slices.SortFunc(
		ptrs,
		func(a, b indexPointer) int { return cmp.Compare(a.start, b.start) },
	)
	return ptrs
}

// oldFileName returns the name of the old data file of p in the directory of key.
func oldFileName(key cesium.ChannelKey, p indexPointer) string {
	return fmt.Sprintf("%d/%d.domain", key, p.file)
}

// segmentCounts returns the number of old data files that the pointers of each of keys
// name on fs. The conversion makes one version 0 segment of a file of a few pointers.
func segmentCounts(fs xfs.FS, keys ...cesium.ChannelKey) map[cesium.ChannelKey]int {
	GinkgoHelper()
	out := make(map[cesium.ChannelKey]int, len(keys))
	for _, key := range keys {
		files := make(set.Set[uint16])
		for _, p := range indexPointers(fs, key) {
			files.Add(p.file)
		}
		out[key] = len(files)
	}
	return out
}

// checkFiles returns the number of check files in the directory of each of keys on fs.
// A missing directory holds none.
func checkFiles(
	fs xfs.FS,
	keys ...cesium.ChannelKey,
) (map[cesium.ChannelKey]int, error) {
	out := make(map[cesium.ChannelKey]int, len(keys))
	for _, key := range keys {
		out[key] = 0
		dir := strconv.FormatUint(uint64(key), 10)
		ok, err := fs.Exists(dir)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		infos, err := fs.List(dir)
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			if strings.HasSuffix(info.Name(), ".chk") {
				out[key]++
			}
		}
	}
	return out, nil
}

// startPass opens fs on the pointer log as openConverted does, calls opened once the
// open, and with it the conversion, is done, and then runs the DB until closeDB or the
// end of the spec.
func startPass(
	ctx context.Context,
	fs xfs.FS,
	opened func(),
	opts ...cesium.Option,
) (db *cesium.DB, closeDB func()) {
	GinkgoHelper()
	db = openDBOnFS(
		ctx,
		fs,
		append([]cesium.Option{cesium.WithPointerLog()}, opts...)...,
	)
	opened()
	stop := StartRun(db.Run)
	closeOnce := sync.OnceValue(func() error {
		stop()
		return db.Close(ctx)
	})
	DeferCleanup(func() { Expect(closeOnce()).To(Succeed()) })
	return db, func() {
		GinkgoHelper()
		Expect(closeOnce()).To(Succeed())
	}
}

// counted returns the number of logs of message in logs.
func counted(logs *observer.ObservedLogs, message string) func() int {
	return func() int { return logs.FilterMessage(message).Len() }
}

// flipFS changes the first byte that a read of a file returns, as the last arm says.
// The bytes on the disk do not change.
type flipFS struct {
	xfs.FS
	mu     sync.Mutex
	suffix string
	masks  []byte
	reads  map[string]int
}

func (f *flipFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *flipFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return flipFile{File: file, fs: f, name: name}, nil
}

// arm changes, from now on, read i at each offset of each file whose name ends with
// suffix by masks[i]. The reads after the last mask, and the reads of the other files,
// return the bytes on the disk.
func (f *flipFS) arm(suffix string, masks ...byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.suffix, f.masks, f.reads = suffix, masks, make(map[string]int)
}

// flip returns the mask of the first byte of a read at off of name.
func (f *flipFS) flip(name string, off int64) byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasSuffix(name, f.suffix) {
		return 0
	}
	at := name + "@" + strconv.FormatInt(off, 10)
	n := f.reads[at]
	if n == len(f.masks) {
		return 0
	}
	f.reads[at]++
	return f.masks[n]
}

type flipFile struct {
	xfs.File
	fs   *flipFS
	name string
}

func (f flipFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if n > 0 {
		p[0] ^= f.fs.flip(f.name, off)
	}
	return n, err
}

// Read is the read of a whole check file, which fits in one call.
func (f flipFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if n > 0 {
		p[0] ^= f.fs.flip(f.name, 0)
	}
	return n, err
}

// opGateFS holds a call of an op on a file whose name ends with the suffix of arm, the
// first one from the arm on, or the one after the count of armAfter: it sends on
// waiting, then waits for release. The op is a read of the file, its create, or a sync
// of its directory.
type opGateFS struct {
	xfs.FS
	mu      sync.Mutex
	suffix  string
	op      string
	skip    int
	waiting chan struct{}
	release chan struct{}
}

func newOpGateFS(fs xfs.FS) *opGateFS {
	return &opGateFS{
		FS:      fs,
		waiting: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
}

// arm holds the next op on a file whose name ends with suffix: "read", "create", or
// "syncdir", whose name is a directory.
func (g *opGateFS) arm(op, suffix string) { g.armAfter(0, op, suffix) }

// armAfter holds the op on a file whose name ends with suffix after n of them pass.
func (g *opGateFS) armAfter(n int, op, suffix string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.op, g.suffix, g.skip = op, suffix, n
}

// hold waits for release when op on name is the one that the gate holds.
func (g *opGateFS) hold(op, name string) {
	g.mu.Lock()
	held := g.op == op && strings.HasSuffix(name, g.suffix)
	if held && g.skip > 0 {
		g.skip, held = g.skip-1, false
	}
	if held {
		g.op = ""
	}
	g.mu.Unlock()
	if held {
		g.waiting <- struct{}{}
		<-g.release
	}
}

func (g *opGateFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return g.FS.Sub(name)
	}
	return g, nil
}

func (g *opGateFS) Open(name string, flag int) (xfs.File, error) {
	if flag&os.O_CREATE != 0 {
		g.hold("create", name)
	}
	f, err := g.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return gateFile{File: f, g: g, name: name}, nil
}

func (g *opGateFS) SyncDir(name string) error {
	g.hold("syncdir", name)
	return g.FS.SyncDir(name)
}

type gateFile struct {
	xfs.File
	g    *opGateFS
	name string
}

func (f gateFile) ReadAt(p []byte, off int64) (int, error) {
	f.g.hold("read", f.name)
	return f.File.ReadAt(p, off)
}

var _ = Describe("Check pass on the pointer log", func() {
	var (
		keys = []cesium.ChannelKey{passIdx, passI32, passStr}
		disk *fault.FS
		old  passSamples
		ins  = PanicLogger()
		logs *observer.ObservedLogs
		none = map[cesium.ChannelKey]int{passIdx: 0, passI32: 0, passStr: 0}
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		old = writePassRoot(ctx, disk)
		disk.Writeback()
		ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
	})
	all := func() map[cesium.ChannelKey][]byte { return old.without(passN, passN) }

	It("Should give each converted segment its check file and its checks, and read "+
		"each sample as before", func(ctx SpecContext) {
		segs := segmentCounts(disk, keys...)
		Expect(segs[passIdx]).To(BeNumerically(">", 2))
		db, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(checkFiles(disk, keys...)).To(Equal(segs))
		Expect(dataOf(ctx, db, keys)).To(Equal(all()))
		closeDB()
		// The orphan pass of the next open keeps the check file of a checked segment
		// only, and the reads check each block against it.
		db, closeDB = startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(checkFiles(disk, keys...)).To(Equal(segs))
		Expect(dataOf(ctx, db, keys)).To(Equal(all()))
		closeDB()
		p := indexPointers(disk, passI32)[0]
		zero(disk, oldFileName(passI32, p), p.offset, 1)
		db, _ = startPass(ctx, disk, func() {}, cesium.WithReadsChecked())
		Expect(dataOf(ctx, db, keys)).Error().To(MatchError(place.ErrCorrupt))
		Expect(counted(logs, riseCut)()).To(BeZero())
	})

	DescribeTable("Should check each block of which two of three reads agree", func(
		ctx SpecContext,
		masks ...byte,
	) {
		flip := &flipFS{FS: disk}
		_, closeDB := startPass(
			ctx,
			flip,
			func() { flip.arm(".domain", masks...) },
			cesium.WithInstrumentation(ins),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		closeDB()
		Expect(counted(logs, riseCut)()).To(BeZero())
		Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		db, _ := startPass(ctx, disk, func() {}, cesium.WithReadsChecked())
		Expect(dataOf(ctx, db, keys)).To(Equal(all()))
	},
		Entry("when the first read is wrong", byte(0xFF)),
		Entry("when the second read is wrong", byte(0), byte(0xFF)),
	)

	It("Should read a check file again when its first read is wrong, and refuse a "+
		"read of its segment when both are", func(ctx SpecContext) {
		_, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		closeDB()
		flip := &flipFS{FS: disk}
		flip.arm(".chk", 0xFF)
		db, closeDB := startPass(ctx, flip, func() {}, cesium.WithReadsChecked())
		Expect(dataOf(ctx, db, keys)).To(Equal(all()))
		closeDB()
		flip.arm(".chk", 1, 2)
		db, _ = startPass(ctx, flip, func() {}, cesium.WithReadsChecked())
		// The read of a data key reads the stamps of its clock too, so the error names
		// the key of the segment.
		Expect(dataOf(ctx, db, []cesium.ChannelKey{passI32})).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("key 1: check file of segment ")),
			MatchError(ContainSubstring(" fails its checksum")),
		))
	})

	It("Should remove the check file of a checked segment that a delete buries", func(
		ctx SpecContext,
	) {
		db, _ := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		Expect(db.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).To(Succeed())
		Eventually(func() (map[cesium.ChannelKey]int, error) {
			return checkFiles(disk, keys...)
		}).Should(Equal(none))
	})

	It("Should leave a segment unchecked when no two reads of a block agree, and log "+
		"it once, newest segment first", func(ctx SpecContext) {
		flip := &flipFS{FS: disk}
		var (
			mu      sync.Mutex
			corrupt int
		)
		db, _ := startPass(
			ctx,
			flip,
			func() { flip.arm(".domain", 1, 2, 3) },
			cesium.WithInstrumentation(ins),
			cesium.WithErrorHandler(func(err error) {
				defer GinkgoRecover()
				Expect(err).To(MatchError(place.ErrCorrupt))
				mu.Lock()
				defer mu.Unlock()
				corrupt++
			}),
		)
		total := 0
		for _, n := range segmentCounts(disk, keys...) {
			total += n
		}
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, failedRead)()).To(Equal(total))
		mu.Lock()
		Expect(corrupt).To(Equal(total))
		mu.Unlock()
		// The conversion numbers the segments of a key from its oldest to its newest.
		last := make(map[any]any)
		for _, entry := range logs.FilterMessage(failedRead).All() {
			fields := entry.ContextMap()
			if id, ok := last[fields["key"]]; ok {
				Expect(fields["segment"]).To(BeNumerically("<", id))
			}
			last[fields["key"]] = fields["segment"]
		}
		Expect(checkFiles(disk, keys...)).To(Equal(none))
		flip.arm(".domain")
		Expect(dataOf(ctx, db, keys)).To(Equal(all()))
	})

	DescribeTable("Should cut the stamps of an older index pointer that do not rise, "+
		"by position, with the samples that they time", func(
		ctx SpecContext,
		from, to int,
		stamp func(i int) telem.TimeStamp,
	) {
		// Each pointer of the index holds 10 samples, and each of the int32 key 15.
		p := indexPointers(disk, passIdx)[from/10]
		Expect(p.size / 8).To(Equal(int64(10)))
		Expect(indexPointers(disk, passI32)[0].size / 4).To(Equal(int64(15)))
		f := MustSucceed(disk.Open(oldFileName(passIdx, p), os.O_RDWR))
		for i := from; i < to; i++ {
			b := binary.LittleEndian.AppendUint64(nil, uint64(stamp(i)))
			MustSucceed(f.WriteAt(b, p.offset+8*int64(i%10)))
		}
		Expect(f.Close()).To(Succeed())
		disk.Writeback()
		segs := segmentCounts(disk, keys...)
		db, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		want := old.without(from, to)
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		Expect(checkFiles(disk, keys...)).To(Equal(segs))
		cuts := logs.FilterMessage(riseCut).AllUntimed()
		Expect(cuts).To(HaveLen(1))
		fields := cuts[0].ContextMap()
		Expect(fields).To(HaveKeyWithValue("key", passIdx))
		Expect(fields).To(HaveKeyWithValue("samples", int64(to-from)))
		// The range lies between the kept stamps on both sides. Cuts up to the end of a
		// pointer here repeat its last kept stamp, so the range holds only that one.
		tr := telem.TimeRange{Start: old.stamps[from-1], End: old.stamps[from-1] + 1}
		if to%10 != 0 {
			tr = telem.TimeRange{Start: old.stamps[from-1] + 1, End: old.stamps[to]}
		}
		Expect(fields).To(HaveKeyWithValue("range", tr.String()))
		closeDB()
		// The cuts are durable, and the reopen finds no stamp that does not rise.
		db, _ = startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		Expect(counted(logs, riseCut)()).To(Equal(1))
	},
		Entry("a zero", 2, 3, func(int) telem.TimeStamp { return 0 }),
		Entry("two zeros", 2, 4, func(int) telem.TimeStamp { return 0 }),
		Entry("a zero, then a repeat of the stamp before it", 3, 5,
			func(i int) telem.TimeStamp {
				return telem.TimeStamp(i-3) * 3 * telem.SecondTS
			}),
		Entry("a zero at the last sample of a pointer of a timed key", 14, 15,
			func(int) telem.TimeStamp { return 0 }),
		Entry("a fall back at the last sample of a pointer of a timed key", 14, 15,
			func(int) telem.TimeStamp { return 12 * telem.SecondTS }),
	)

	DescribeTable("Should keep the stamps of an older index pointer that repeat the "+
		"one before them, with the samples that they time", func(
		ctx SpecContext,
		from, to int,
		stamp telem.TimeStamp,
	) {
		// Each pointer of the index holds 10 samples, and each of the int32 key 15.
		p := indexPointers(disk, passIdx)[from/10]
		Expect(p.size / 8).To(Equal(int64(10)))
		Expect(indexPointers(disk, passI32)[0].size / 4).To(Equal(int64(15)))
		f := MustSucceed(disk.Open(oldFileName(passIdx, p), os.O_RDWR))
		stamps := slices.Clone(old.stamps)
		for i := from; i < to; i++ {
			stamps[i] = stamp
			b := binary.LittleEndian.AppendUint64(nil, uint64(stamp))
			MustSucceed(f.WriteAt(b, p.offset+8*int64(i%10)))
		}
		Expect(f.Close()).To(Succeed())
		disk.Writeback()
		want := all()
		want[passIdx] = telem.NewSeries(stamps).Data
		segs := segmentCounts(disk, keys...)
		db, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		Expect(counted(logs, riseCut)()).To(BeZero())
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		Expect(checkFiles(disk, keys...)).To(Equal(segs))
		closeDB()
		db, _ = startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		Expect(counted(logs, riseCut)()).To(BeZero())
	},
		Entry("a repeat of the stamp before it", 3, 4, 3*telem.SecondTS),
		Entry("a repeat at the end of the pointer", 9, 10, 9*telem.SecondTS),
		Entry("repeats of its first stamp in every later sample", 1, 10,
			telem.SecondTS),
		Entry("repeats up to the last sample of a pointer of a timed key", 13, 15,
			13*telem.SecondTS),
	)

	DescribeTable("Should cut the first stamps of an index pointer that change after "+
		"the conversion, with the samples that they time", func(
		ctx SpecContext,
		from, to int,
	) {
		p := indexPointers(disk, passIdx)[from/10]
		db, _ := startPass(
			ctx,
			disk,
			func() {
				zero(disk, oldFileName(passIdx, p), p.offset, 8*int64(to-from))
			},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(dataOf(ctx, db, keys)).To(Equal(old.without(from, to)))
	},
		Entry("in the first pointer", 0, 2),
		Entry("in a pointer that starts inside a pointer of a timed key", 10, 12),
		Entry("in each sample of that pointer", 10, 20),
	)

	It("Should cut each span of stamps that do not rise in one pointer", func(
		ctx SpecContext,
	) {
		p := indexPointers(disk, passIdx)[0]
		zero(disk, oldFileName(passIdx, p), p.offset+2*8, 8)
		zero(disk, oldFileName(passIdx, p), p.offset+5*8, 2*8)
		disk.Writeback()
		db, _ := startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		cuts := logs.FilterMessage(riseCut).AllUntimed()
		Expect(cuts).To(HaveLen(1))
		tr := telem.TimeRange{Start: old.stamps[1] + 1, End: old.stamps[7]}
		Expect(cuts[0].ContextMap()).To(SatisfyAll(
			HaveKeyWithValue("samples", int64(3)),
			HaveKeyWithValue("range", tr.String()),
		))
		Expect(checkFiles(disk, keys...)).To(Equal(segmentCounts(disk, keys...)))
		ints := slices.Concat(old.ints[:2], old.ints[3:5], old.ints[7:])
		data := MustSucceed(dataOf(ctx, db, keys))
		Expect(data[passI32]).To(Equal(telem.NewSeries(ints).Data))
		Expect(data[passIdx]).To(Equal(telem.NewSeries(
			slices.Concat(old.stamps[:2], old.stamps[3:5], old.stamps[7:]),
		).Data))
		Expect(data[passStr]).To(Equal(telem.NewSeries(
			slices.Concat(old.strs[:2], old.strs[3:5], old.strs[7:]),
		).Data))
	})

	It("Should read rising stamps, none of them zero, and each sample at its own "+
		"stamp, from each crash image of a write of the old layout", func(
		ctx SpecContext,
	) {
		for image := range uint64(32) {
			written := MustSucceed(fault.New(fault.Config{}))
			writePassRoot(ctx, written)
			crashed := MustSucceed(written.Crash(fault.CrashConfig{
				RunKey:            image,
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  0.5,
			}))
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db, closeDB := startPass(
				ctx,
				crashed,
				func() {},
				cesium.WithInstrumentation(ins),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(1), "image %d", image)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			stampAt := make(map[telem.Alignment]telem.TimeStamp)
			var prev telem.TimeStamp
			for _, series := range fr.Get(passIdx).Series {
				for j := range int(series.Len()) {
					stamp := series.ValueAt[telem.TimeStamp](j)
					Expect(stamp).To(BeNumerically(">", prev), "image %d", image)
					prev = stamp
					stampAt[series.Alignment.AddSamples(uint32(j))] = stamp
				}
			}
			for _, series := range fr.Get(passI32).Series {
				for j := range int(series.Len()) {
					v := telem.TimeStamp(series.ValueAt[int32](j)) * telem.SecondTS
					Expect(stampAt).To(HaveKeyWithValue(
						series.Alignment.AddSamples(uint32(j)),
						v,
					), "image %d", image)
				}
			}
			for _, series := range fr.Get(passStr).Series {
				for j := range int(series.Len()) {
					stamp, ok := stampAt[series.Alignment.AddSamples(uint32(j))]
					Expect(ok).To(BeTrue(), "image %d", image)
					i := int(stamp/telem.SecondTS) - 1
					Expect(series.At(j)).To(HaveLen(i%7+1), "image %d", image)
				}
			}
			closeDB()
		}
	})

	It("Should finish the pass after a crash at each of its events, and keep the cuts "+
		"of the rise check", func(ctx SpecContext) {
		// A zero inside the oldest index pointer gives the pass two entries: the
		// Tombstones of the rise check, then the Check.
		p := indexPointers(disk, passIdx)[0]
		zero(disk, oldFileName(passIdx, p), p.offset+16, 8)
		disk.Writeback()
		want := old.without(2, 3)
		segs := segmentCounts(disk, keys...)
		// check opens image, a crash image of the pass, on a goroutine of the pass, so
		// it returns errors and asserts nothing.
		check := func(image *fault.FS) error {
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			// The spec can end while a check runs, and GoRun panics off the Ginkgo
			// goroutine once its context ends, so a check ignores that end.
			ctx := context.WithoutCancel(ctx)
			id, _, err := cesium.RootIdentity(image)
			if err != nil {
				return err
			}
			db, err := cesium.Open(
				ctx,
				"",
				cesium.WithFS(image),
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithInstrumentation(ins),
				cesium.WithIdentity(id),
			)
			if err != nil {
				return err
			}
			stop := GoRun(ctx, db.Run)
			for deadline := time.Now().Add(30 * time.Second); counted(
				logs,
				roundDone,
			)() == 0; {
				if time.Now().After(deadline) {
					return errors.Join(
						errors.New("the pass did not finish"),
						stop(),
						db.Close(ctx),
					)
				}
				time.Sleep(time.Millisecond)
			}
			got, err := dataOf(ctx, db, keys)
			files, filesErr := checkFiles(image, keys...)
			if err = errors.Join(err, filesErr, stop(), db.Close(ctx)); err != nil {
				return err
			}
			if !maps.EqualFunc(got, want, bytes.Equal) {
				return errors.New("the read differs from the cut samples")
			}
			if !maps.Equal(files, segs) {
				return errors.Newf("the check files %v differ from the segments %v",
					files, segs)
			}
			return nil
		}
		var (
			mu       sync.Mutex
			taking   bool
			images   int
			failures []string
		)
		take := func() {
			mu.Lock()
			defer mu.Unlock()
			if !taking {
				return
			}
			image, err := disk.Crash(fault.CrashConfig{
				RunKey:            uint64(images),
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  0.5,
			})
			if err == nil {
				err = check(image)
			}
			if err != nil {
				failures = append(failures, fmt.Sprintf("image %d: %v", images, err))
			}
			images++
		}
		db, closeDB := startPass(
			ctx,
			eventFS{FS: disk, onEvent: take},
			func() {
				mu.Lock()
				taking = true
				mu.Unlock()
			},
			cesium.WithInstrumentation(ins),
		)
		// A failed spec checks no more images while its cleanup closes db.
		DeferCleanup(func() {
			mu.Lock()
			taking = false
			mu.Unlock()
		})
		// The pass checks a crash image at each of its events before it goes on, so it
		// takes about half the default wait alone under the race detector.
		Eventually(counted(logs, roundDone)).WithTimeout(time.Minute).Should(Equal(1))
		mu.Lock()
		taking = false
		mu.Unlock()
		Expect(dataOf(ctx, db, keys)).To(Equal(want))
		closeDB()
		Expect(images).To(BeNumerically(">", 10))
		Expect(failures).To(BeEmpty())
	})

	Describe("Changes during the pass", func() {
		var gate *opGateFS
		BeforeEach(func() { gate = newOpGateFS(disk) })

		It("Should drop the check of a segment that a delete buries during its pass",
			func(ctx SpecContext) {
				db, _ := startPass(
					ctx,
					gate,
					func() { gate.arm("read", ".domain") },
					cesium.WithInstrumentation(ins),
				)
				Eventually(gate.waiting).Should(Receive())
				Expect(db.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).To(Succeed())
				close(gate.release)
				Eventually(counted(logs, roundDone)).Should(Equal(1))
				Expect(counted(logs, staleCheck)()).To(Equal(1))
				Expect(checkFiles(disk, keys...)).To(Equal(none))
				Expect(logs.FilterLevelExact(zapcore.ErrorLevel).Len()).To(BeZero())
				Expect(dataOf(ctx, db, keys)).To(Equal(old.without(0, passN)))
			})

		DescribeTable("Should drop the check of a segment whose key a Drop takes "+
			"during its pass, and remove the directory with no error", func(
			ctx SpecContext,
			op, suffix string,
		) {
			var (
				mu       sync.Mutex
				reported []error
			)
			db, _ := startPass(
				ctx,
				gate,
				func() { gate.arm(op, suffix) },
				cesium.WithInstrumentation(ins),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reported = append(reported, err)
				}),
			)
			Eventually(gate.waiting).Should(Receive())
			// The Drop waits for a check file in progress, so it goes on its own
			// goroutine.
			dropped := make(chan error, 1)
			go func() { dropped <- db.Delete(keys) }()
			close(gate.release)
			Eventually(dropped).Should(Receive(Succeed()))
			for _, key := range keys {
				dir := strconv.FormatUint(uint64(key), 10)
				Eventually(func() (bool, error) { return disk.Exists(dir) }).
					Should(BeFalse())
			}
			Eventually(counted(logs, staleCheck)).Should(BeNumerically(">=", 1))
			Expect(logs.FilterLevelExact(zapcore.ErrorLevel).Len()).To(BeZero())
			mu.Lock()
			defer mu.Unlock()
			Expect(reported).To(BeEmpty())
		},
			Entry("at the read of a block", "read", ".domain"),
			Entry("at the create of the check file", "create", ".chk"),
			Entry("at the sync of the directory of the check file", "syncdir",
				strconv.FormatUint(uint64(passStr), 10)),
		)
	})

	It(
		"Should keep the check file of a Check whose log entry failed its sync, which a "+
			"restart can replay",
		func(ctx SpecContext) {
			failing := &checkSyncFS{FS: disk}
			db := openDBOnFS(
				ctx,
				failing,
				cesium.WithPointerLog(),
				cesium.WithInstrumentation(ins),
				cesium.WithErrorHandler(func(error) {}),
			)
			stop := StartRun(db.Run, MatchError(cesium.ErrLogSyncFailed))
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			stop()
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrLogSyncFailed))
			db, _ = startPass(ctx, disk, func() {}, cesium.WithReadsChecked())
			Expect(dataOf(ctx, db, keys)).To(Equal(all()))
		},
	)

	It("Should try again a cut of the rise check that a writer's claim holds, after "+
		"TryInterval", func(ctx SpecContext) {
		const (
			tryInterval                   = time.Minute
			extra       cesium.ChannelKey = 4
		)
		p := indexPointers(disk, passIdx)[0]
		zero(disk, oldFileName(passIdx, p), p.offset+16, 8)
		disk.Writeback()
		segs := segmentCounts(disk, keys...)
		gate := newOpGateFS(disk)
		fake := timetestutil.NewClock(time.Unix(0, 0))
		db, _ := startPass(
			ctx,
			gate,
			func() { gate.arm("read", ".domain") },
			cesium.WithInstrumentation(ins),
			cesium.WithClock(fake),
			cesium.WithGCConfig(
				cesium.GCConfig{Rate: 1 << 40, TryInterval: tryInterval},
			),
		)
		Eventually(gate.waiting).Should(Receive())
		awaitSwitchArmed(fake)
		// The other timers of the clock start with the DB, before the pass.
		base := fake.Pending()
		// A writer of a new key timed by the clock claims the clock from its start, so
		// its claim reaches the cut of the zeroed stamp.
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: extra, Index: passIdx, DataType: telem.Int32T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{extra},
			Clock:    passIdx,
			Start:    old.stamps[0],
		}))
		close(gate.release)
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		Expect(counted(logs, heldCut)()).To(Equal(1))
		Expect(counted(logs, riseCut)()).To(BeZero())
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(fake.Pending).Should(Equal(base + 1))
		fake.Advance(tryInterval - time.Millisecond)
		Consistently(counted(logs, riseCut)).Should(BeZero())
		Expect(fake.Pending()).To(Equal(base + 1))
		fake.Advance(time.Millisecond)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(counted(logs, riseCut)()).To(Equal(1))
		Expect(checkFiles(disk, keys...)).To(Equal(segs))
		Expect(dataOf(ctx, db, keys)).To(Equal(old.without(2, 3)))
	})
})

// checkSyncFS fails the first sync of the first log file that comes after the sync of a
// check file, with no sync of the disk, so the bytes of the log entry stay for a
// restart to read. The file of the next log, which the DB prepares early, syncs.
type checkSyncFS struct {
	xfs.FS
	mu sync.Mutex
	// armed is true from the sync of a check file to the failed sync of the log file.
	armed, done bool
}

func (f *checkSyncFS) Sub(name string) (xfs.FS, error) {
	if name != "" {
		return f.FS.Sub(name)
	}
	return f, nil
}

func (f *checkSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return checkSyncFile{File: file, fs: f, name: path.Base(name)}, nil
}

type checkSyncFile struct {
	xfs.File
	fs   *checkSyncFS
	name string
}

func (f checkSyncFile) Sync() error {
	f.fs.mu.Lock()
	switch {
	case strings.HasSuffix(f.name, ".chk") && !f.fs.done:
		f.fs.armed = true
	case f.name == log.Name(1) && f.fs.armed:
		f.fs.armed, f.fs.done = false, true
		f.fs.mu.Unlock()
		return errors.New("sync failed")
	}
	f.fs.mu.Unlock()
	return f.File.Sync()
}
