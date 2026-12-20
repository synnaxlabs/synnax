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
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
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
	// opened is true once the process opened log 2, and ready closes at the next sync
	// of a directory, which ends each prepare of log 2.
	opened bool
	ready  chan struct{}
}

// prepared returns a channel that closes once the process prepared log 2.
func (h *headerFault) prepared() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	return h.ready
}

// synced closes ready at the first sync of a directory after an open of log 2.
func (h *headerFault) synced(name string, dir bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !dir {
		h.opened = h.opened || name == log.Name(2)
		return
	}
	if h.ready == nil {
		h.ready = make(chan struct{})
	}
	if h.opened {
		select {
		case <-h.ready:
		default:
			close(h.ready)
		}
	}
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
	f.h.synced(name, false)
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
	if err := f.FS.SyncDir(name); err != nil {
		return err
	}
	f.h.synced(name, true)
	return nil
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

// steadyExecutor runs the steps of a DB one at a time, in order, and lets a caller wait
// until none waits or runs. The log writes a mark after an entry only when no other
// entry waits, so the number of entries that fit in a log depends on time. One step at
// a time lets a write that waits for a durable entry go on only after the step of the
// log ends, and a caller that waits after each entry gives the same number to each
// process.
// A step that calls park leaves the order and goes on alone.
type steadyExecutor struct {
	mu     sync.Mutex
	ended  *sync.Cond
	queue  []func()
	busy   bool
	parked chan struct{}
}

func newSteadyExecutor() *steadyExecutor {
	e := &steadyExecutor{parked: make(chan struct{})}
	e.ended = sync.NewCond(&e.mu)
	return e
}

// park lets the steps after the calling step run while it waits. Only a step of e may
// call it.
func (e *steadyExecutor) park() { e.parked <- struct{}{} }

func (e *steadyExecutor) run(f func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queue = append(e.queue, f)
	if !e.busy {
		e.busy = true
		go e.drain()
	}
}

func (e *steadyExecutor) drain() {
	for {
		e.mu.Lock()
		if len(e.queue) == 0 {
			e.busy = false
			e.ended.Broadcast()
			e.mu.Unlock()
			return
		}
		f := e.queue[0]
		e.queue = e.queue[1:]
		e.mu.Unlock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f()
		}()
		select {
		case <-done:
		case <-e.parked:
		}
	}
}

func (e *steadyExecutor) wait() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for e.busy {
		e.ended.Wait()
	}
}

func openHeaderDB(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (*cesium.DB, error) {
	return cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs), heldIdentity(fs),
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
	return errors.Join(err, w.Close(ctx))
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
	var (
		disk = MustSucceed(fault.New(fault.Config{}))
		e    = newSteadyExecutor()
		// The fault of h never fires: it only shows when log 2 is ready.
		h  = &headerFault{at: -1}
		db = MustSucceed(openHeaderDB(
			ctx,
			headerFaultFS{FS: disk, h: h},
			cesium.WithExecutor(e.run),
		))
		stop  = GoRun(ctx, db.Run)
		acked int64
	)
	// Log 2 is ready, and the step that prepared it gave the DB its answer, before the
	// first commit, as in each steady process of a headerCase. So each steady process
	// has the same entries in log 1, also when the owner starts late.
	Eventually(h.prepared()).Should(BeClosed())
	e.wait()
	Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
	Expect(commitHeaderClock(ctx, db, 1, func() bool {
		return acked == count
	}, func(n int64) {
		acked = n
		e.wait()
	})).To(Succeed())
	lost := MustSucceed(disk.Crash(fault.CrashConfig{}))
	traceFiles("steady before close", disk)
	Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
	traceFiles("steady after close", disk)
	if clean {
		return disk
	}
	return lost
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
	Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
	db = MustSucceed(openHeaderDB(ctx, disk))
	Expect(storedSeconds(ctx, db)).To(Equal(end))
	Expect(db.Close(ctx)).To(Succeed())
}

// failure returns why the DB on the image is wrong, or no text.
func (i headerImage) failure(ctx context.Context) string {
	GinkgoHelper()
	db, err := openHeaderDB(ctx, i.disk)
	if err != nil {
		return fmt.Sprintf("%s: open: %v", i.name, err)
	}
	n, err := storedSeconds(ctx, db)
	Expect(db.Close(ctx)).To(Succeed())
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
	// clean. With none, there is no earlier process.
	before int64
	// noSync makes each sync of the root fail for the next process, which can then
	// refuse to open.
	noSync bool
	// steady gives the process the same number of entries in log 1 as each other steady
	// process. An earlier process is always steady.
	steady bool
	// switched is true when the earlier process leaves log 2 live. The process that
	// finds the full disk then refuses to open, since an open writes the header of the
	// live log again.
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
}

// triedNextFS calls tried at each look at the file of a next log once armed holds
// true. Each prepare of a next log starts with that look, whether the file exists or
// not.
type triedNextFS struct {
	xfs.FS
	armed *atomic.Bool
	tried func()
}

func (f triedNextFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return triedNextFS{FS: sub, armed: f.armed, tried: f.tried}, nil
}

func (f triedNextFS) Stat(name string) (xfs.FileInfo, error) {
	if f.armed.Load() && slices.ContainsFunc(
		[]uint64{2, 3, 4},
		func(n uint64) bool { return name == log.Name(n) },
	) {
		f.tried()
	}
	return f.FS.Stat(name)
}

// reopen opens the DB on disk again, with no room for log 2, writes to it, and returns
// the images of its calls and the error of its writes.
func (c headerCase) reopen(
	ctx context.Context,
	disk *fault.FS,
	im *headerImages,
) ([]headerImage, error) {
	GinkgoHelper()
	im.mu.Lock()
	im.phase, im.armed = "second", func() bool { return true }
	im.mu.Unlock()
	var (
		tried    = make(chan struct{})
		armed    = &atomic.Bool{}
		e        = newSteadyExecutor()
		next     xfs.FS
		refusals error
	)
	next = triedNextFS{
		FS: noNextLogFS{
			FS:  &snapFS{inner: disk, onEvent: im.take},
			end: &atomic.Int64{},
		},
		armed: armed,
		tried: sync.OnceFunc(func() { close(tried) }),
	}
	if c.noSync {
		next = noRootSyncFS{FS: next}
	}
	db, err := openHeaderDB(ctx, next, cesium.WithExecutor(e.run))
	stop := func() error { return nil }
	if err == nil {
		n := MustSucceed(storedSeconds(ctx, db))
		Expect(n).To(BeNumerically(">=", im.acked.Load()))
		armed.Store(true)
		stop = GoRun(ctx, db.Run)
		// The prepare of the next log ended, and the DB took its answer, before the
		// first commit, as in each steady process of a headerCase. With no room for log
		// 2, it fails when log 1 is live.
		Eventually(tried).Should(BeClosed())
		e.wait()
		more := 0
		refusals = commitHeaderClock(ctx, db, n+1, func() bool {
			more++
			return more > 3
		}, func(n int64) {
			im.acked.Store(n)
			e.wait()
		})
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
		Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
	}
	return list, refusals
}

func (c headerCase) run(ctx context.Context) headerResult {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	if c.before > 0 {
		disk = steadyDisk(ctx, c.before, true)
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
	if c.switched {
		// The open refuses on the full disk. When it does not, the images of the next
		// process are still checked before the table checks the refusal.
		Expect(err).To(Or(Succeed(), MatchError(syscall.ENOSPC)))
		out.full = err != nil
		if err == nil {
			Expect(db.Close(ctx)).To(Succeed())
		}
		out.finish(ctx, c, disk, im, true, nil)
		return out
	}
	Expect(err).ToNot(HaveOccurred())
	stop := GoRun(ctx, db.Run)
	// Log 2 is ready before the first commit, so its header fails while log 1 has
	// room. A steady process also waits for the step that gave the DB the answer. A
	// process that prepares log 2 only once log 1 is full is a spec of its own.
	Eventually(h.prepared()).Should(BeClosed())
	wait()
	traceFiles(fmt.Sprintf("run %d start", c.before), disk)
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
	traceFiles(fmt.Sprintf("run %d end", c.before), disk)
	fmt.Fprintf(
		os.Stderr,
		"TRACE run before=%d kill=%d dir=%v noSync=%v full=%v acked=%d commits=%d after=%d err=%q\n",
		c.before,
		c.kill,
		c.dir,
		c.noSync,
		out.full,
		out.acked,
		commits,
		after,
		fmt.Sprint(err),
	)
	out.finish(ctx, c, disk, im, out.full, errors.Join(err, stop(), db.Close(ctx)))
	return out
}

// finish runs the next process of c on disk when next is true. It checks the images of
// both processes first, then the writes of the next process, then closed, the error of
// the first process.
func (r *headerResult) finish(
	ctx context.Context,
	c headerCase,
	disk *fault.FS,
	im *headerImages,
	next bool,
	closed error,
) {
	GinkgoHelper()
	if next {
		list, refusals := c.reopen(ctx, disk, im)
		r.images, r.failures = len(list), c.failures(ctx, list)
		Expect(r.failures).To(BeEmpty(), "%d images", r.images)
		Expect(refusals).ToNot(HaveOccurred(), "the writes of the next process")
	}
	// A dead process, or a log whose directory sync failed, closes with its error.
	Expect(closed).To(Or(
		Succeed(),
		MatchError(errKilled),
		MatchError(log.ErrSyncFailed),
	))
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

// heldNextFS holds each open of log 2 until release closes, while the step that opens
// it parks, as a checkpointer that starts late does.
type heldNextFS struct {
	xfs.FS
	park    func()
	release <-chan struct{}
}

func (f heldNextFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return heldNextFS{FS: sub, park: f.park, release: f.release}, nil
}

func (f heldNextFS) Open(name string, flag int) (xfs.File, error) {
	if name == log.Name(2) {
		select {
		case <-f.release:
		default:
			f.park()
			<-f.release
		}
	}
	return f.FS.Open(name, flag)
}

var _ = Describe("Check: a full disk at the header of the next log", func() {
	DescribeTable("Should open with every acked sample after the process dies at any "+
		"later call, the DB opens again on the full disk, and the power fails",
		func(ctx SpecContext, at int64, kept int, dir, noSync bool) {
			var failures []string
			images, trials, full := 0, 0, 0
			for kill := range Sweep(8, 24) {
				c := headerCase{
					at: at, kept: kept, kill: kill + 1, dir: dir, noSync: noSync,
				}
				r := c.run(ctx)
				trials++
				if r.full {
					full++
				}
				images += r.images
				failures = append(failures, r.failures...)
			}
			Expect(failures).To(BeEmpty(), "%d images", images)
			Expect(full).To(Equal(trials), "the header write fails")
			Expect(images).To(BeNumerically(">", 50))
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
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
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
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			db = MustSucceed(openHeaderDB(ctx, image))
			Expect(storedSeconds(ctx, db)).To(Equal(acked))
			Expect(db.Close(ctx)).To(Succeed())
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
			full := headerCase{
				at: log.HeaderCopy, kill: 1, steady: true,
			}.run(ctx).acked
			fmt.Fprintf(os.Stderr, "TRACE calibration full=%d\n", full)
			var (
				failures []string
				first    int
			)
			for before := full - 4; before <= full; before++ {
				for kill := 1; kill <= 3; kill++ {
					c := headerCase{
						at:     log.HeaderCopy,
						kill:   kill,
						dir:    dir,
						before: before,
						noSync: noSync,
						steady: true,
					}
					r := c.run(ctx)
					if r.full && r.acked == before {
						first++
					}
					failures = append(failures, r.failures...)
				}
			}
			Expect(failures).To(BeEmpty())
			Expect(first).To(
				BeNumerically(">=", 3),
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
			full := headerCase{
				at: log.HeaderCopy, kill: 1, steady: true,
			}.run(ctx).acked
			r := headerCase{
				at:       at,
				kept:     kept,
				kill:     1,
				before:   full + 2,
				steady:   true,
				switched: true,
			}.run(ctx)
			Expect(r.failures).To(BeEmpty(), "%d images", r.images)
			Expect(r.full).To(BeTrue(), "the open refuses on the full disk")
			Expect(r.images).To(BeNumerically(">", 10))
		},
		Entry("before the first copy of its header", int64(0), 0),
		Entry("in the first copy", int64(0), 40),
		Entry("before the second copy", int64(log.HeaderCopy), 0),
		Entry("in the second copy", int64(log.HeaderCopy), 40),
	)

	DescribeTable("Should keep every acked sample when an open fails or must wait for "+
		"disk space",
		func(ctx SpecContext, clean, next bool) {
			count := int64(10)
			if next {
				count = headerCase{
					at: log.HeaderCopy, kill: 1, steady: true,
				}.run(ctx).acked + 2
			}
			disk := steadyDisk(ctx, count, clean)
			live := nextLogLive(disk)
			// Each image is the disk of a service that starts again after a refusal.
			all := fault.CrashConfig{DataSurvivalRate: 1, EntrySurvivalRate: 1}
			Expect(openHeaderDB(ctx, noRootSyncFS{FS: disk})).Error().
				To(MatchError(syscall.EIO))
			goesOn(ctx, MustSucceed(disk.Crash(all)), count)
			refused := 0
			for from := 1; ; from++ {
				d := &fillingDisk{from: from}
				timer := timetestutil.NewClock(time.Unix(1000000, 0))
				var reported atomic.Bool
				db, err := openHeaderDB(ctx, fillingFS{FS: disk, d: d},
					cesium.WithClock(timer),
					cesium.WithErrorHandler(func(err error) {
						if errors.Is(err, syscall.ENOSPC) {
							reported.Store(true)
						}
					}),
				)
				if err == nil {
					if !d.full() {
						d.makeRoom()
						Expect(db.Close(ctx)).To(Succeed())
						break
					}
					// A refused startup frame can leave a reader open. No writer can
					// pass it.
					stop := GoRun(ctx, db.Run)
					Expect(reported.Load()).To(BeTrue())
					Expect(storedSeconds(ctx, db)).To(Equal(count))
					cfg := cesium.WriterConfig{
						Channels: []cesium.ChannelKey{headerClock},
						Clock:    headerClock,
						Start:    telem.TimeStamp(count+1) * telem.SecondTS,
					}
					Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
						MatchError(
							syscall.ENOSPC,
						),
						MatchError(ContainSubstring("pending")),
					))
					// Keep sweeping the same startup sequence on the image before the
					// retry.
					disk = MustSucceed(disk.Crash(all))
					d.makeRoom()
					var w *cesium.Writer
					Eventually(func() error {
						timer.Advance(time.Second)
						w, err = db.OpenWriter(ctx, cfg)
						return err
					}).WithTimeout(time.Minute).Should(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
					Expect(storedSeconds(ctx, db)).To(Equal(count))
					Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
					refused++
					goesOn(ctx, MustSucceed(disk.Crash(all)), count)
					continue
				}
				Expect(err).To(MatchError(syscall.ENOSPC))
				refused++
				goesOn(ctx, MustSucceed(disk.Crash(all)), count)
			}
			goesOn(ctx, disk, count)
			Expect(live).To(Equal(next), "the log that is live")
			Expect(refused).To(BeNumerically(">=", 3), "the writes of an open")
		},
		Entry("with the first log live after a clean stop", true, false),
		Entry("with the first log live after a power loss", false, false),
		Entry("with the next log live after a clean stop", true, true),
		Entry("with the next log live after a power loss", false, true),
	)
	DescribeTable(
		"Should refuse the Sync that does not fit in a full log 1 when log 2 "+
			"comes only then and its header fails, and keep every acked sample",
		func(ctx SpecContext, at int64) {
			full := MatchError(
				ContainSubstring("does not fit in log 1: log file is full"),
			)
			// fits is the count of Syncs that log 1 takes when log 2 never comes.
			var fits int64
			e := newSteadyExecutor()
			db := MustSucceed(openHeaderDB(ctx, noNextLogFS{
				FS:  MustSucceed(fault.New(fault.Config{})),
				end: &atomic.Int64{},
			}, cesium.WithExecutor(e.run)))
			stop := GoRun(ctx, db.Run)
			Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
			Expect(commitHeaderClock(ctx, db, 1, func() bool { return fits > 1_000 },
				func(n int64) {
					fits = n
					e.wait()
				},
			)).To(full)
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())

			disk := MustSucceed(fault.New(fault.Config{}))
			h := &headerFault{at: at, kill: math.MaxInt}
			e = newSteadyExecutor()
			release := make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			DeferCleanup(free)
			db = MustSucceed(openHeaderDB(ctx, heldNextFS{
				FS:      headerFaultFS{FS: disk, h: h},
				park:    e.park,
				release: release,
			}, cesium.WithExecutor(e.run)))
			stop = GoRun(ctx, db.Run)
			Expect(db.CreateChannel(ctx, headerChannel)).To(Succeed())
			var acked int64
			refused := commitHeaderClock(
				ctx,
				db,
				1,
				func() bool { return acked > fits },
				func(n int64) {
					acked = n
					e.wait()
					Expect(
						h.hasFailed(),
					).To(BeFalse(), "an ack after the failed header")
					if n == fits {
						// Log 1 has no room for the next Sync, and log 2 comes now.
						free()
						Eventually(h.prepared()).Should(BeClosed())
						e.wait()
					}
				},
			)
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			stored := make([]int64, 0, 2)
			for _, d := range []xfs.FS{image, disk} {
				db = MustSucceed(openHeaderDB(ctx, d))
				n := MustSucceed(storedSeconds(ctx, db))
				Expect(n).To(BeNumerically(">=", acked), "an acked sample is lost")
				stored = append(stored, n)
				Expect(db.Close(ctx)).To(Succeed())
			}
			Expect(refused).To(full)
			Expect(acked).To(Equal(fits))
			Expect(h.hasFailed()).To(BeTrue(), "the header write of log 2 fails")
			Expect(stored).To(HaveEach(fits))
		},
		Entry("before the first copy", int64(0)),
		Entry("before the second copy", int64(log.HeaderCopy)),
	)
})

func traceFiles(at string, disk xfs.FS) {
	entries, err := disk.List("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "TRACE files %s: %v\n", at, err)
		return
	}
	var b []string
	for _, e := range entries {
		b = append(b, fmt.Sprintf("%s:%d", e.Name(), e.Size()))
	}
	fmt.Fprintf(os.Stderr, "TRACE files %s: %v live2=%v\n", at, b, nextLogLive(disk))
}
