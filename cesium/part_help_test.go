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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// segmentFile returns the name in fs of the one segment file of key.
func segmentFile(fs xfs.FS, key cesium.ChannelKey) string {
	GinkgoHelper()
	dir := strconv.FormatUint(uint64(key), 10)
	var segs []string
	for _, e := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(e.Name(), ".seg") {
			segs = append(segs, e.Name())
		}
	}
	Expect(segs).To(HaveLen(1))
	return dir + "/" + segs[0]
}

// openSegment opens the one segment file of key on fs for reads and writes.
func openSegment(fs xfs.FS, key cesium.ChannelKey) xfs.File {
	GinkgoHelper()
	return MustSucceed(fs.Open(segmentFile(fs, key), os.O_RDWR))
}

// flip flips the low bit of the byte at file offset off of the one segment of key.
func flip(fs xfs.FS, key cesium.ChannelKey, off int64) {
	GinkgoHelper()
	f := openSegment(fs, key)
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	b[0] ^= 1
	MustSucceed(f.WriteAt(b, off))
	Expect(f.Close()).To(Succeed())
}

// openParted opens a DB on fs and clock whose switches put each sealed record in a
// part.
func openParted(
	ctx context.Context,
	fs xfs.FS,
	clock *timetestutil.Clock,
	opts ...cesium.Option,
) *cesium.DB {
	GinkgoHelper()
	return openDBOnFS(ctx, fs, append([]cesium.Option{
		cesium.WithClock(clock),
		cesium.WithPartSize(telem.Byte),
	}, opts...)...)
}

// mustOpenParted is openParted for a DB that runs until the end of the spec.
func mustOpenParted(
	ctx context.Context,
	fs xfs.FS,
	clock *timetestutil.Clock,
	opts ...cesium.Option,
) *cesium.DB {
	GinkgoHelper()
	db := DeferCloseContext(openParted(ctx, fs, clock, opts...))
	StartRun(db.Run)
	return db
}

// partedDB is a database on the pointer log whose switches the spec makes, with parts
// when parted is true.
type partedDB struct {
	*cesium.DB
	fs       xfs.FS
	clock    *timetestutil.Clock
	parted   bool
	fileSize telem.Size
	// opts are more options of the next open.
	opts  []cesium.Option
	stop  func()
	heads int
	// taken sees the heads of the last open.
	taken *heads
}

func openPartedDB(ctx context.Context, parted bool) *partedDB {
	GinkgoHelper()
	return openSizedPartedDB(ctx, parted, 800*telem.Byte)
}

// openSizedPartedDB opens a partedDB whose channel files hold at most fileSize bytes,
// so a writer starts a segment each fileSize bytes.
func openSizedPartedDB(
	ctx context.Context,
	parted bool,
	fileSize telem.Size,
) *partedDB {
	GinkgoHelper()
	d := &partedDB{
		fs:       xfs.NewMem(),
		clock:    timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)),
		parted:   parted,
		fileSize: fileSize,
		heads:    1,
	}
	d.open(ctx)
	DeferCleanup(func(ctx SpecContext) { d.close(ctx) })
	return d
}

func (d *partedDB) open(ctx context.Context) {
	GinkgoHelper()
	size := telem.Gigabyte
	if d.parted {
		size = telem.Byte
	}
	watch, taken := watchHeads()
	d.taken = taken
	d.DB = MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
		watch,
		cesium.WithFS(d.fs), heldIdentity(d.fs),
		cesium.WithClock(d.clock),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithFileSizeCap(d.fileSize),
		cesium.WithPartSize(size),
	}, d.opts...)...))
	d.stop = StartRun(d.Run)
	awaitSwitchArmed(d.clock)
}

func (d *partedDB) close(ctx context.Context) {
	GinkgoHelper()
	d.stop()
	Expect(d.Close(ctx)).To(Succeed())
}

// switchHead switches the log, which must hold an entry, and waits until the state
// takes the parts of its head.
func (d *partedDB) switchHead() {
	GinkgoHelper()
	d.heads++
	d.clock.Advance(25 * time.Hour)
	d.taken.await(uint64(d.heads))
}

// catchUp sets the head count of d to its newest head, after switches that a full log
// started.
func (d *partedDB) catchUp() {
	GinkgoHelper()
	for _, info := range MustSucceed(d.fs.List("")) {
		var n int
		if _, err := fmt.Sscanf(info.Name(), "%016x.head", &n); err == nil {
			d.heads = max(d.heads, n)
		}
	}
}

// parts returns the names of the part files in rising order.
func (d *partedDB) parts() []string {
	GinkgoHelper()
	var parts []string
	for _, info := range MustSucceed(d.fs.List("")) {
		if strings.HasSuffix(info.Name(), ".part") {
			parts = append(parts, info.Name())
		}
	}
	slices.Sort(parts)
	return parts
}

// reopen opens d again. Its state then names each part of its newest head, and its part
// cache holds nothing.
func (d *partedDB) reopen(ctx context.Context) {
	GinkgoHelper()
	d.close(ctx)
	d.open(ctx)
}

// The keys of the reads over parts: the first samples of data1 take their stamps from
// clock2, which was its index then, and the others from clock1.
const (
	clock1 cesium.ChannelKey = iota + 1
	data1
	data2
	clock2
)

// slotChannels returns clock and each key of data on it, as slotFrame writes them.
func slotChannels(
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) []testutil.Channel {
	chs := make([]testutil.Channel, 0, 1+len(data))
	chs = append(
		chs,
		testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
	)
	for _, key := range data {
		chs = append(chs, testutil.Channel{
			Key: key, Index: clock, DataType: telem.Int64T,
		})
	}
	return chs
}

// slot returns the start of write slot i.
func slot(i int) telem.TimeStamp { return telem.TimeStamp(100*i+1) * telem.SecondTS }

// slotFrame returns a frame of clock and of each key of data in slot i, of n samples at
// stamps that the spec draws from r.
func slotFrame(
	r *rand.Rand,
	i, n int,
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) cesium.Frame {
	stamps := make([]telem.TimeStamp, n)
	stamp := slot(i)
	for j := range stamps {
		stamps[j] = stamp
		stamp += telem.TimeStamp(1+r.IntN(90_000/n)) * telem.MillisecondTS
	}
	fr := telem.UnaryFrame(clock, telem.NewSeries(stamps))
	for _, key := range data {
		values := make([]int64, n)
		for j := range values {
			values[j] = int64(1_000_000*int(key) + 1000*i + j)
		}
		fr = fr.Append(key, telem.NewSeries(values))
	}
	return fr
}

// tail returns the samples of key in fr from sample n on, as a frame, and the stamp of
// the first.
func tail(
	fr cesium.Frame,
	clock, key cesium.ChannelKey,
	n int,
) (telem.TimeStamp, cesium.Frame) {
	stamps := fr.Get(clock).Series[0].Unmarshal[telem.TimeStamp]()
	values := fr.Get(key).Series[0].Unmarshal[int64]()
	return stamps[n], telem.UnaryFrame(key, telem.NewSeries(values[n:]))
}

var (
	errPartRead = errors.New("part read failed")
	errPartOpen = errors.New("part open failed")
)

// A partRoot is a root whose index 1 and data channel 2 hold the samples at 10, 11, and
// 12 s, and whose index 3 holds one sample far ahead, all in part 1.
type partRoot struct {
	*unreadFS
	// disk is the file system under unreadFS.
	disk  *fault.FS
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
	disk := MustSucceed(fault.New(fault.Config{}))
	r := &partRoot{
		unreadFS: &unreadFS{FS: disk},
		disk:     disk,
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

// switchLog moves the clock past the age of a log until the state takes the parts of a
// new head. An empty log does not switch, so switchLog first writes a sample to channel
// 100. A switch that the open or an earlier call asked for waits for that sample, so
// switchLog waits for two.
func (r *partRoot) switchLog(ctx context.Context) {
	GinkgoHelper()
	for range 2 {
		last := r.taken.count()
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
		Eventually(func() int {
			r.clock.Advance(25 * time.Hour)
			return r.taken.count()
		}).Should(BeNumerically(">", last))
	}
}

// size returns the bytes of the samples of r, less those that switchLog wrote.
func (r *partRoot) size() telem.Size {
	return sampleSize(r.db) - 8*telem.Size(r.filled)
}

// kill opens r again on its files at one instant, as a process that died leaves them.
func (r *partRoot) kill(ctx context.Context) {
	GinkgoHelper()
	image := MustSucceed(r.disk.Crash(fault.CrashConfig{
		DataSurvivalRate:  1,
		EntrySurvivalRate: 1,
	}))
	r.close(ctx)
	r.disk, r.unreadFS = image, &unreadFS{FS: image}
	r.open(ctx)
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
