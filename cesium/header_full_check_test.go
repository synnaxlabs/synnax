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
	"sync"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// errKilled is the error of each call that a killed process makes to its disk.
var errKilled = errors.New("the process is dead")

// headerFault fails the first write of the header copy at offset at of log 2 as a full
// disk does, and kills the process that uses the disk after kill more calls that change
// the disk. With dir, the next sync of a directory after the failed write fails too.
type headerFault struct {
	at   int64
	kept int
	kill int
	dir  bool
	mu   sync.Mutex
	// failed is true once the header write failed, and calls counts the calls that
	// change the disk after it.
	failed, dead bool
	calls        int
}

// enter returns the error of a call to a disk whose process is dead.
func (h *headerFault) enter() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dead {
		return errKilled
	}
	return nil
}

// leave counts a call that changed the disk.
func (h *headerFault) leave() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failed {
		h.calls++
		h.dead = h.dead || h.calls > h.kill
	}
}

func (h *headerFault) hasFailed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failed
}

// failHeader reports whether a write of n bytes at off to the log name is the header
// write that fails.
func (h *headerFault) failHeader(name string, n int, off int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failed || name != log.Name(2) || n != log.HeaderSize || off != h.at {
		return false
	}
	h.failed = true
	return true
}

// failDir reports whether a directory sync is the one that fails.
func (h *headerFault) failDir() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	fails := h.dir && h.failed
	if fails {
		h.dir = false
	}
	return fails
}

// headerFaultFS is a disk with the faults of h.
type headerFaultFS struct {
	xfs.FS
	h *headerFault
}

func (f headerFaultFS) Open(name string, flag int) (xfs.File, error) {
	if err := f.h.enter(); err != nil {
		return nil, err
	}
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		f.h.leave()
	}
	return headerFaultFile{File: file, name: name, h: f.h}, nil
}

func (f headerFaultFS) Sub(name string) (xfs.FS, error) {
	if err := f.h.enter(); err != nil {
		return nil, err
	}
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return headerFaultFS{FS: sub, h: f.h}, nil
}

func (f headerFaultFS) Remove(name string) error {
	if err := f.h.enter(); err != nil {
		return err
	}
	defer f.h.leave()
	return f.FS.Remove(name)
}

func (f headerFaultFS) SyncDir(name string) error {
	if err := f.h.enter(); err != nil {
		return err
	}
	defer f.h.leave()
	if f.h.failDir() {
		return syscall.EIO
	}
	return f.FS.SyncDir(name)
}

type headerFaultFile struct {
	xfs.File
	name string
	h    *headerFault
}

func (f headerFaultFile) Write(b []byte) (int, error) {
	if err := f.h.enter(); err != nil {
		return 0, err
	}
	defer f.h.leave()
	return f.File.Write(b)
}

func (f headerFaultFile) WriteAt(b []byte, off int64) (int, error) {
	if err := f.h.enter(); err != nil {
		return 0, err
	}
	if f.h.failHeader(f.name, len(b), off) {
		defer f.h.leave()
		n, err := f.File.WriteAt(b[:f.h.kept], off)
		return n, errors.Join(err, syscall.ENOSPC)
	}
	defer f.h.leave()
	return f.File.WriteAt(b, off)
}

func (f headerFaultFile) Sync() error {
	if err := f.h.enter(); err != nil {
		return err
	}
	defer f.h.leave()
	return f.File.Sync()
}

// noRootSyncFS is a disk that fails each sync of its root.
type noRootSyncFS struct{ xfs.FS }

func (f noRootSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	return noRootSyncFS{FS: sub}, nil
}

func (f noRootSyncFS) SyncDir(name string) error {
	if name == "" {
		return syscall.EIO
	}
	return f.FS.SyncDir(name)
}

// fillingDisk is full from the write number from of its process on. The first write
// that fails keeps half of its bytes.
type fillingDisk struct {
	mu           sync.Mutex
	from, writes int
}

// write returns how many of n bytes the next write keeps, and whether it fails.
func (d *fillingDisk) write(n int) (kept int, full bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writes++
	if d.writes < d.from {
		return n, false
	}
	if d.writes == d.from {
		return n / 2, true
	}
	return 0, true
}

// full reports whether a write failed.
func (d *fillingDisk) full() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.writes >= d.from
}

// makeRoom lets each later write pass.
func (d *fillingDisk) makeRoom() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.from = math.MaxInt
}

type fillingFS struct {
	xfs.FS
	d *fillingDisk
}

func (f fillingFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return fillingFile{File: file, d: f.d}, nil
}

func (f fillingFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return fillingFS{FS: sub, d: f.d}, nil
}

type fillingFile struct {
	xfs.File
	d *fillingDisk
}

func (f fillingFile) Write(b []byte) (int, error) {
	kept, full := f.d.write(len(b))
	n, err := f.File.Write(b[:kept])
	if full {
		err = errors.Join(err, syscall.ENOSPC)
	}
	return n, err
}

func (f fillingFile) WriteAt(b []byte, off int64) (int, error) {
	kept, full := f.d.write(len(b))
	n, err := f.File.WriteAt(b[:kept], off)
	if full {
		err = errors.Join(err, syscall.ENOSPC)
	}
	return n, err
}

// headerImage is the disk after a power loss, and the samples that were acked before.
type headerImage struct {
	disk  *fault.FS
	acked int64
	name  string
}

// headerImages takes crash images of disk, each with the count of acked samples.
type headerImages struct {
	mu    sync.Mutex
	disk  *fault.FS
	armed func() bool
	acked atomic.Int64
	list  []headerImage
	phase string
	calls int
}

// take adds one image for each way that the power loss can keep the changes that are
// not durable.
func (i *headerImages) take() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.armed() {
		return
	}
	acked := i.acked.Load()
	i.calls++
	for _, c := range []struct {
		name string
		cfg  fault.CrashConfig
	}{
		{name: "nothing kept"},
		{name: "bytes kept, entries lost", cfg: fault.CrashConfig{
			DataSurvivalRate: 1,
		}},
		{name: "half kept", cfg: fault.CrashConfig{
			RunKey:            uint64(i.calls),
			DataSurvivalRate:  0.5,
			TornRate:          0.5,
			EntrySurvivalRate: 0.5,
		}},
	} {
		i.list = append(i.list, headerImage{
			disk:  MustSucceed(i.disk.Crash(c.cfg)),
			acked: acked,
			name:  fmt.Sprintf("%s, call %d, %s", i.phase, i.calls, c.name),
		})
	}
}

const headerClock = cesium.ChannelKey(1)

var headerChannel = cesium.Channel{
	Key:      headerClock,
	IsIndex:  true,
	DataType: telem.TimestampT,
}

// steadyExecutor runs the steps of a DB, and lets a caller wait until none runs. The
// log writes a mark after an entry only when no other entry waits, so the number of
// entries that fit in a log depends on time. A caller that waits after each entry gives
// about the same number to each process. The state also appends entries of its own, so
// the number can still differ by a few samples.
type steadyExecutor struct {
	mu      sync.Mutex
	ended   *sync.Cond
	running int
}

func newSteadyExecutor() *steadyExecutor {
	e := &steadyExecutor{}
	e.ended = sync.NewCond(&e.mu)
	return e
}

func (e *steadyExecutor) run(f func()) {
	e.mu.Lock()
	e.running++
	e.mu.Unlock()
	go func() {
		f()
		e.mu.Lock()
		defer e.mu.Unlock()
		e.running--
		e.ended.Broadcast()
	}()
}

func (e *steadyExecutor) wait() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for e.running > 0 {
		e.ended.Wait()
	}
}

func openHeaderDB(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (*cesium.DB, error) {
	return cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs),
		cesium.WithPointerLog(),
		cesium.WithRandom(rand.NewPCG(1, 2)),
		cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		cesium.WithLogFileSize(telem.Size(log.MinFileSizeAt(log.MinDeleteReserve))),
		cesium.WithErrorHandler(func(error) {}),
	}, opts...)...)
}

// commitHeaderClock opens a writer of the clock, then commits and syncs one sample for
// each second from second on, until done reports true or a call fails. It calls acked
// after each one.
func commitHeaderClock(
	ctx context.Context,
	db *cesium.DB,
	second int64,
	done func() bool,
	acked func(int64),
) error {
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{headerClock},
		Clock:    headerClock,
		Start:    telem.TimeStamp(second) * telem.SecondTS,
	})
	if err != nil {
		return err
	}
	for ; err == nil && !done(); second++ {
		if _, _, err = w.Write(ctx, telem.UnaryFrame(
			headerClock,
			telem.NewSeriesSecondsTSV(telem.TimeStamp(second)),
		), nil); err != nil {
			break
		}
		if _, _, err = w.Commit(ctx, nil); err != nil {
			break
		}
		if err = w.Sync(ctx); err == nil {
			acked(second)
		}
	}
	return errors.Join(err, w.Close())
}

// storedSeconds returns the count of the stored samples of the clock, and an error when
// they are not the seconds from 1 on.
func storedSeconds(ctx context.Context, db *cesium.DB) (int64, error) {
	fr, err := db.Read(ctx, telem.TimeRangeMax, headerClock)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, s := range fr.Get(headerClock).Series {
		for _, t := range s.Unmarshal[telem.TimeStamp]() {
			n++
			if t != telem.TimeStamp(n)*telem.SecondTS {
				return 0, errors.Newf("sample %d is %v", n, t)
			}
		}
	}
	return n, nil
}

// steadyDisk returns the disk of a process that committed count samples and then
// stopped clean or lost its power.
func steadyDisk(ctx context.Context, count int64, clean bool) *fault.FS {
	GinkgoHelper()
	disk, _ := steadyDiskUntil(ctx, clean, func(_ *fault.FS, acked int64) bool {
		return acked == count
	})
	return disk
}

// switchedDisk returns the disk of a process that committed samples until log 2 was
// live, and one more, and then stopped clean or lost its power. It also returns the
// count of the samples.
func switchedDisk(ctx context.Context, clean bool) (*fault.FS, int64) {
	GinkgoHelper()
	live := int64(-1)
	return steadyDiskUntil(ctx, clean, func(disk *fault.FS, acked int64) bool {
		if live < 0 && nextLogLive(disk) {
			live = acked
		}
		return acked >= 1_000 || (live >= 0 && acked > live)
	})
}

// steadyDiskUntil returns the disk of a process that committed samples until done
// reported true, and then stopped clean or lost its power. It also returns the count of
// the samples.
func steadyDiskUntil(
	ctx context.Context,
	clean bool,
	done func(disk *fault.FS, acked int64) bool,
) (*fault.FS, int64) {
	GinkgoHelper()
	var (
		disk  = MustSucceed(fault.New(fault.Config{}))
		e     = newSteadyExecutor()
		db    = MustSucceed(openHeaderDB(ctx, disk, cesium.WithExecutor(e.run)))
		stop  = GoRun(ctx, db.Run)
		acked int64
	)
	Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
	Expect(commitHeaderClock(ctx, db, 1, func() bool {
		return done(disk, acked)
	}, func(n int64) {
		acked = n
		e.wait()
	})).To(Succeed())
	lost := MustSucceed(disk.Crash(fault.CrashConfig{}))
	Expect(errors.Join(stop(), db.Close())).To(Succeed())
	if clean {
		return disk, acked
	}
	return lost, acked
}

// nextLogLive reports whether log 2 on disk has a header.
func nextLogLive(disk xfs.FS) bool {
	GinkgoHelper()
	if !MustSucceed(disk.Exists(log.Name(2))) {
		return false
	}
	db, ok := log.HeaderDB(MustSucceed(xfs.ReadFile(disk, log.Name(2))))
	return ok && db != 0
}

// goesOn opens the DB on disk, which must hold acked samples, commits three more, and
// opens it again.
func goesOn(ctx context.Context, disk xfs.FS, acked int64) {
	GinkgoHelper()
	db := MustSucceed(openHeaderDB(ctx, disk))
	Expect(storedSeconds(ctx, db)).To(Equal(acked))
	stop := GoRun(ctx, db.Run)
	end := acked + 3
	Expect(commitHeaderClock(ctx, db, acked+1, func() bool {
		return acked == end
	}, func(n int64) { acked = n })).To(Succeed())
	Expect(errors.Join(stop(), db.Close())).To(Succeed())
	db = MustSucceed(openHeaderDB(ctx, disk))
	Expect(storedSeconds(ctx, db)).To(Equal(end))
	Expect(db.Close()).To(Succeed())
}

// failure returns why the DB on the image is wrong, or no text.
func (i headerImage) failure(ctx context.Context) string {
	GinkgoHelper()
	db, err := openHeaderDB(ctx, i.disk)
	if err != nil {
		return fmt.Sprintf("%s: open: %v", i.name, err)
	}
	n, err := storedSeconds(ctx, db)
	Expect(db.Close()).To(Succeed())
	if err != nil {
		return fmt.Sprintf("%s: read: %v", i.name, err)
	}
	if n < i.acked {
		return fmt.Sprintf("%s: %d samples of %d acked", i.name, n, i.acked)
	}
	return ""
}

// headerCase is a history of a DB whose process finds a full disk at the header of
// log 2 and dies, whose next process finds no room for log 2 and writes to log 1, and
// whose power then fails.
type headerCase struct {
	// at, kept, kill, and dir are those of headerFault. The first call after the failed
	// write removes log 2, so the process dies with log 2 gone.
	at   int64
	kept int
	kill int
	dir  bool
	// before is the count of samples that an earlier process commits before it stops
	// clean. With none and no switched, there is no earlier process.
	before int64
	// noSync makes each sync of the root fail for the next process, which can then
	// refuse to open.
	noSync bool
	// steady gives the process about the same number of entries in log 1 as each other
	// steady process. An earlier process is always steady.
	steady bool
	// switched makes the earlier process commit until log 2 is live, and once more, in
	// place of before samples.
	switched bool
}

// headerResult is what the images of a headerCase show.
type headerResult struct {
	failures []string
	images   int
	// full is true when the process found the full disk, and acked is the count of
	// acked samples at that time.
	full  bool
	acked int64
	// refused is true when the earlier process left log 2 live. The process then finds
	// the full disk at its open and refuses to open, since an open writes the header of
	// the live log again.
	refused bool
}

// reopen opens the DB on disk again, with no room for log 2, writes to it, and returns
// the images of its calls.
func (c headerCase) reopen(
	ctx context.Context,
	disk *fault.FS,
	im *headerImages,
) []headerImage {
	GinkgoHelper()
	im.mu.Lock()
	im.phase, im.armed = "second", func() bool { return true }
	im.mu.Unlock()
	var next xfs.FS = noNextLogFS{
		FS:  &snapFS{inner: disk, onEvent: im.take},
		end: &atomic.Int64{},
	}
	if c.noSync {
		next = noRootSyncFS{FS: next}
	}
	db, err := openHeaderDB(ctx, next)
	stop := func() error { return nil }
	if err == nil {
		n := MustSucceed(storedSeconds(ctx, db))
		Expect(n).To(BeNumerically(">=", im.acked.Load()))
		stop = GoRun(ctx, db.Run)
		more := 0
		Expect(commitHeaderClock(ctx, db, n+1, func() bool {
			more++
			return more > 3
		}, im.acked.Store)).To(Succeed())
	} else {
		Expect(c.noSync).To(BeTrue(), "the next open: %v", err)
		Expect(err).To(MatchError(syscall.EIO))
	}
	// The power fails while the next process still holds the DB.
	im.take()
	im.mu.Lock()
	list := im.list
	im.armed = func() bool { return false }
	im.mu.Unlock()
	if err == nil {
		Expect(errors.Join(stop(), db.Close())).To(Succeed())
	}
	return list
}

func (c headerCase) run(ctx context.Context) headerResult {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	switch {
	case c.switched:
		disk, c.before = switchedDisk(ctx, true)
	case c.before > 0:
		disk = steadyDisk(ctx, c.before, true)
	}
	live := c.before > 0 && nextLogLive(disk)
	if c.switched {
		Expect(live).To(BeTrue(), "log 2 is live")
	}
	var (
		h    = &headerFault{at: c.at, kept: c.kept, kill: c.kill, dir: c.dir}
		im   = &headerImages{disk: disk, armed: h.hasFailed, phase: "first"}
		out  = headerResult{acked: c.before}
		opts []cesium.Option
		wait = func() {}
	)
	if c.steady {
		e := newSteadyExecutor()
		opts, wait = append(opts, cesium.WithExecutor(e.run)), e.wait
	}
	im.acked.Store(c.before)
	db, err := openHeaderDB(ctx, headerFaultFS{
		FS: &snapFS{inner: disk, onEvent: im.take},
		h:  h,
	}, opts...)
	if live {
		Expect(err).To(MatchError(syscall.ENOSPC))
		out.full, out.refused = true, true
		list := c.reopen(ctx, disk, im)
		out.images, out.failures = len(list), c.failures(ctx, list)
		return out
	}
	Expect(err).ToNot(HaveOccurred())
	stop := GoRun(ctx, db.Run)
	if c.before == 0 {
		Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
	}
	after, commits := 0, 0
	err = commitHeaderClock(ctx, db, c.before+1, func() bool {
		commits++
		if h.hasFailed() {
			after++
		}
		return after > 6 || commits > 400
	}, func(n int64) {
		if !h.hasFailed() {
			out.acked = n
		}
		im.acked.Store(n)
		wait()
	})
	out.full = h.hasFailed()
	// A dead process, or a log whose directory sync failed, closes with its error.
	Expect(errors.Join(err, stop(), db.Close())).To(Or(
		Succeed(),
		MatchError(errKilled),
		MatchError(log.ErrSyncFailed),
	))
	if !out.full {
		return out
	}

	list := c.reopen(ctx, disk, im)
	out.images, out.failures = len(list), c.failures(ctx, list)
	return out
}

// failures returns why the DB on each image of list is wrong.
func (c headerCase) failures(ctx context.Context, list []headerImage) []string {
	GinkgoHelper()
	var out []string
	for _, image := range list {
		if f := image.failure(ctx); f != "" {
			out = append(
				out,
				fmt.Sprintf("%d before, kill %d, %s", c.before, c.kill, f),
			)
		}
	}
	return out
}

var _ = Describe("Check: a full disk at the header of the next log", func() {
	DescribeTable("Should open with every acked sample after the process dies at any "+
		"later call, the DB opens again on the full disk, and the power fails",
		func(ctx SpecContext, at int64, kept int, dir, noSync bool) {
			var failures []string
			images := 0
			for kill := range Sweep(8, 24) {
				c := headerCase{
					at: at, kept: kept, kill: kill + 1, dir: dir, noSync: noSync,
				}
				r := c.run(ctx)
				Expect(r.full).To(BeTrue(), "the header write fails")
				images += r.images
				failures = append(failures, r.failures...)
			}
			Expect(images).To(BeNumerically(">", 50))
			Expect(failures).To(BeEmpty(), "%d images", images)
		},
		Entry("a full disk before the first copy", int64(0), 0, false, false),
		Entry("a full disk in the first copy", int64(0), 40, false, false),
		Entry("a full disk before the second copy",
			int64(log.HeaderCopy), 0, false, false),
		Entry("a full disk in the second copy",
			int64(log.HeaderCopy), 40, false, false),
		Entry("a full disk before the second copy, and a failed directory sync",
			int64(log.HeaderCopy), 0, true, false),
		Entry("a full disk before the second copy, and no directory sync after the "+
			"next open", int64(log.HeaderCopy), 0, true, true),
	)

	DescribeTable("Should open with every acked sample when the power failed while a "+
		"process wrote the zeros of the next log, and go on in that log",
		func(ctx SpecContext, size int) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := MustSucceed(openHeaderDB(ctx, disk))
			stop := GoRun(ctx, db.Run)
			Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
			var acked int64
			ack := func(n int64) { acked = n }
			Expect(commitHeaderClock(
				ctx, db, 1, func() bool { return acked == 10 }, ack,
			)).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(errors.Join(stop(), db.Close())).To(Succeed())
			f := MustSucceed(image.Open(
				log.Name(2), os.O_CREATE|os.O_RDWR|os.O_TRUNC,
			))
			MustSucceed(f.WriteAt(make([]byte, size), 0))
			Expect(f.Close()).To(Succeed())

			db = MustSucceed(openHeaderDB(ctx, image))
			Expect(storedSeconds(ctx, db)).To(Equal(acked))
			stop = GoRun(ctx, db.Run)
			Expect(commitHeaderClock(ctx, db, acked+1, func() bool {
				// The DB makes log 3 once log 2 is live.
				return acked > 1_000 || MustSucceed(image.Exists(log.Name(3)))
			}, ack)).To(Succeed())
			Expect(image.Exists(log.Name(3))).To(BeTrue(), "log 2 is live")
			Expect(errors.Join(stop(), db.Close())).To(Succeed())
			db = MustSucceed(openHeaderDB(ctx, image))
			Expect(storedSeconds(ctx, db)).To(Equal(acked))
			Expect(db.Close()).To(Succeed())
		},
		Entry("an empty file", 0),
		Entry("a file of one byte", 1),
		Entry("a file that ends between the header copies", log.HeaderCopy),
		Entry("a file that ends one byte before the frames", log.FramesStart-1),
		Entry("a file that ends where the frames start", log.FramesStart),
		Entry("a file that ends one byte early",
			int(log.MinFileSizeAt(log.MinDeleteReserve))-1),
	)

	DescribeTable("Should do so when the process that finds the full disk writes no "+
		"frame after the clean stop of the one before it",
		func(ctx SpecContext, dir, noSync bool) {
			probe := headerCase{
				at: log.HeaderCopy, kill: 1, steady: true,
			}.run(ctx)
			var (
				before   = probe.acked
				failures = probe.failures
				kill     = 1
			)
			// The edge of log 1 moves by a few samples from one process to the next, so
			// each case moves before toward it, until the first commit of the process
			// finds the full disk at each kill.
			for cases := 0; kill <= 3 && cases < 30; cases++ {
				r := headerCase{
					at:     log.HeaderCopy,
					kill:   kill,
					dir:    dir,
					before: before,
					noSync: noSync,
					steady: true,
				}.run(ctx)
				Expect(r.full).To(BeTrue(), "the header write fails")
				failures = append(failures, r.failures...)
				GinkgoWriter.Printf(
					"%d before, kill %d: refused %t, %d acked\n",
					before, kill, r.refused, r.acked,
				)
				switch {
				case r.refused:
					before--
				case r.acked > before:
					before++
				default:
					kill++
				}
			}
			Expect(failures).To(BeEmpty())
			Expect(kill).To(
				BeNumerically(">", 3),
				"the first commit of a process finds the full disk",
			)
		},
		Entry("and dies", false, false),
		Entry("and its directory sync fails", true, false),
		Entry("and dies, and the next process cannot sync the root", false, true),
		Entry("and its directory sync fails, as for the next process", true, true),
	)

	DescribeTable(
		"Should refuse to open on a full disk once the next log is live, and "+
			"keep every acked sample when the power fails",
		func(ctx SpecContext, at int64, kept int) {
			r := headerCase{
				at:       at,
				kept:     kept,
				kill:     1,
				steady:   true,
				switched: true,
			}.run(ctx)
			Expect(r.images).To(BeNumerically(">", 10))
			Expect(r.failures).To(BeEmpty(), "%d images", r.images)
		},
		Entry("before the first copy of its header", int64(0), 0),
		Entry("in the first copy", int64(0), 40),
		Entry("before the second copy", int64(log.HeaderCopy), 0),
		Entry("in the second copy", int64(log.HeaderCopy), 40),
	)

	DescribeTable("Should open with every acked sample once the disk works again, "+
		"after each open on a broken disk refused",
		func(ctx SpecContext, clean, next bool) {
			var (
				disk  *fault.FS
				count = int64(10)
			)
			if next {
				disk, count = switchedDisk(ctx, clean)
			} else {
				disk = steadyDisk(ctx, count, clean)
			}
			Expect(nextLogLive(disk)).To(Equal(next))
			// Each image is the disk of a service that starts again after a refusal.
			all := fault.CrashConfig{DataSurvivalRate: 1, EntrySurvivalRate: 1}
			Expect(openHeaderDB(ctx, noRootSyncFS{FS: disk})).Error().
				To(MatchError(syscall.EIO))
			goesOn(ctx, MustSucceed(disk.Crash(all)), count)
			refused := 0
			for from := 1; ; from++ {
				d := &fillingDisk{from: from}
				db, err := openHeaderDB(ctx, fillingFS{FS: disk, d: d})
				if err == nil {
					Expect(d.full()).To(BeFalse(), "an open past a failed write")
					d.makeRoom()
					Expect(db.Close()).To(Succeed())
					break
				}
				Expect(err).To(MatchError(syscall.ENOSPC))
				refused++
				goesOn(ctx, MustSucceed(disk.Crash(all)), count)
			}
			Expect(refused).To(BeNumerically(">=", 3), "the writes of an open")
			goesOn(ctx, disk, count)
		},
		Entry("with the first log live after a clean stop", true, false),
		Entry("with the first log live after a power loss", false, false),
		Entry("with the next log live after a clean stop", true, true),
		Entry("with the next log live after a power loss", false, true),
	)
})
