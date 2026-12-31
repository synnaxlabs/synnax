// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// headerRoot is a disk that fails writes of the header of a log as a full disk does:
// the copy at at keeps kept bytes of the failed write.
type headerRoot struct {
	*fault.FS
	mu    sync.Mutex
	fails int
	at    int64
	kept  int
	// failed counts the failed header writes, and removed and synced the removals and
	// the directory syncs.
	failed, removed, synced int
	// before and after run around each call that changes the disk, with its name.
	before, after func(call string)
}

func (r *headerRoot) around(call string) func() {
	r.mu.Lock()
	before, after := r.before, r.after
	r.mu.Unlock()
	if before != nil {
		before(call)
	}
	return func() {
		if after != nil {
			after(call)
		}
	}
}

func (r *headerRoot) arm(fails int, at int64, kept int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fails, r.at, r.kept = fails, at, kept
}

func (r *headerRoot) failures() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

func (r *headerRoot) Open(name string, flag int) (xfs.File, error) {
	f, err := r.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return headerRootFile{File: f, r: r, name: name}, nil
}

func (r *headerRoot) Remove(name string) error {
	defer r.around("remove")()
	r.mu.Lock()
	r.removed++
	r.mu.Unlock()
	return r.FS.Remove(name)
}

func (r *headerRoot) SyncDir(name string) error {
	defer r.around("syncdir")()
	r.mu.Lock()
	r.synced++
	r.mu.Unlock()
	return r.FS.SyncDir(name)
}

type headerRootFile struct {
	xfs.File
	r    *headerRoot
	name string
}

func (f headerRootFile) WriteAt(b []byte, off int64) (int, error) {
	header := len(b) == log.HeaderSize && (off == 0 || off == log.HeaderCopy)
	if !header {
		defer f.r.around("write")()
		return f.File.WriteAt(b, off)
	}
	defer f.r.around("header")()
	f.r.mu.Lock()
	fails, kept := f.r.fails > 0 && off == f.r.at, f.r.kept
	if fails {
		f.r.fails--
		f.r.failed++
	}
	f.r.mu.Unlock()
	if fails {
		n, err := f.File.WriteAt(b[:kept], off)
		return n, errors.Join(err, syscall.ENOSPC)
	}
	return f.File.WriteAt(b, off)
}

func (f headerRootFile) Sync() error {
	defer f.r.around("sync")()
	return f.File.Sync()
}

// idOf returns the number that headerEntry gave the entry of records.
func idOf(records []log.Record) uint64 {
	switch r := records[0].(type) {
	case *log.Commit:
		return r.Alignment
	case *log.Drop:
		return uint64(r.Key)
	}
	return 0
}

// headerEntry returns the entry number id of n bytes: a commit, or a delete.
func headerEntry(id uint64, commit bool, n int) *log.Entry {
	GinkgoHelper()
	var e log.Entry
	if commit {
		e.Add(&log.Commit{
			Samples:   1,
			Alignment: id,
			Slots:     make([]log.Slot, (n-48)/16),
		})
		return &e
	}
	e.Add(&log.Drop{Key: uint32(id)})
	return fill(&e, n)
}

// frameAfter returns the offset of the first frame of log gen in b from at on that
// passes its check, or -1.
func frameAfter(b []byte, gen uint64, at int64) int64 {
	for at = log.NextMagic(b, 0, at); at >= 0; at = log.NextMagic(b, 0, at+8) {
		if _, err := log.DecodeFrame(b[at:], db, gen, uint64(at)); err == nil {
			return at
		}
	}
	return -1
}

// headerReader reads the logs of a DB in order, as a recovery must.
type headerReader struct {
	// seq is the sequence of the next entry, and prev the checksum of the last frame.
	seq  uint64
	prev uint32
	dec  log.Decoder
	// ids are the numbers of the entries, and clean is true when the last frame is a
	// clean mark.
	ids   []uint64
	clean bool
}

// header returns the header of log gen, whose bytes are b, and false when the log has
// none. It returns an error for a header that no recovery may take.
func (r *headerReader) header(b []byte, gen uint64) (log.Header, bool, error) {
	h, err := log.DecodeHeader(b, db, gen, 0)
	if err != nil {
		h, err = log.DecodeHeader(b[log.HeaderCopy:], db, gen, log.HeaderCopy)
	}
	if err != nil {
		if at := frameAfter(b, gen, log.FramesStart); at >= 0 || gen == generation {
			return h, false, errors.Newf(
				"log %d has no header, and a frame at %d", gen, at,
			)
		}
		return h, false, nil
	}
	if h.Sequence != r.seq || h.PrevCRC != r.prev && gen > generation {
		return h, false, errors.Newf(
			"log %d links to entry %d, but the log before it ends at entry %d",
			gen, h.Sequence, r.seq,
		)
	}
	return h, true, nil
}

// frame returns the frame of log gen that follows end, with its place, and false when
// there is none.
func (r *headerReader) frame(b []byte, gen uint64, end int64) (log.Frame, int64, bool) {
	next := (end + log.BlockSize - 1) &^ (log.BlockSize - 1)
	for _, at := range []int64{end, next} {
		f, err := log.DecodeFrame(b[at:], db, gen, uint64(at))
		if err == nil && f.Sequence == r.seq && f.PrevCRC == r.prev {
			return f, at, true
		}
	}
	return log.Frame{}, 0, false
}

// take adds the entries of f, the next frame.
func (r *headerReader) take(f log.Frame) error {
	GinkgoHelper()
	entries := f.Entries
	for range f.Count {
		n := MustSucceed(r.dec.Reset(entries))
		entries = entries[n:]
		record, _, err := r.dec.Next()
		if err != nil {
			return err
		}
		r.ids = append(r.ids, idOf([]log.Record{record}))
	}
	r.clean = f.Count == 0 && f.Clean
	r.seq, r.prev = r.seq+uint64(f.Count), f.CRC
	return nil
}

// headerLogBytes returns the bytes of log gen in fs, and the size of its file. A power
// loss while Prepare writes the zeros of a log leaves a short file. Zeros stand for the
// rest of one that ends before its first frame.
func headerLogBytes(fs xfs.FS, gen uint64) (b []byte, size int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(log.Name(gen), os.O_RDONLY))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	size = MustSucceed(f.Stat()).Size()
	b = make([]byte, max(size, log.FramesStart+log.BlockSize))
	if size > 0 {
		MustSucceed(f.ReadAt(b[:size], 0))
	}
	return b, size
}

// readHeaderLogs reads the logs in fs from log generation on, as a recovery must: it
// returns the numbers of the entries in sequence order and whether the last frame is a
// clean mark. It returns an error for logs that no recovery may take.
func readHeaderLogs(fs xfs.FS) (ids []uint64, clean bool, err error) {
	GinkgoHelper()
	r := &headerReader{seq: 1}
	for gen := uint64(generation); MustSucceed(fs.Exists(log.Name(gen))); gen++ {
		b, size := headerLogBytes(fs, gen)
		h, ok, err := r.header(b, gen)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			break
		}
		if h.Size != uint64(size) {
			return nil, false, errors.Newf(
				"log %d has %d bytes, not the %d of its header", gen, size, h.Size,
			)
		}
		r.prev = h.CRC()
		end := int64(log.FramesStart)
		for {
			f, at, ok := r.frame(b, gen, end)
			if !ok {
				break
			}
			if err = r.take(f); err != nil {
				return nil, false, err
			}
			end = at + int64(f.Size())
		}
		if at := frameAfter(b, gen, end); at >= 0 {
			return nil, false, errors.Newf(
				"log %d holds a frame at %d after its end at %d", gen, at, end,
			)
		}
	}
	return r.ids, r.clean, nil
}

// headerRun is a log over a headerRoot, with what its hooks reported.
type headerRun struct {
	root  *headerRoot
	clock *timetestutil.Clock
	l     *log.Log
	ran   chan error
	// stop ends the context of the Run of l.
	stop context.CancelFunc
	mu   sync.Mutex
	// gen is the live log, and durable the numbers of the durable entries in order.
	gen     uint64
	durable []uint64
	// refusedIn is the number of the first commit that did not fit in a log.
	refusedIn map[uint64]uint64
	// asked is the log whose file the log waits for, or zero, and asks counts the
	// Prepares. failedAt is when the file of the next log last failed.
	asked    uint64
	asks     int
	failedAt time.Time
	steps    int
	images   []headerLogImage
	faults   []string
}

type headerLogImage struct {
	disk    *fault.FS
	durable int
	name    string
}

func (r *headerRun) faultf(format string, args ...any) {
	r.faults = append(r.faults, fmt.Sprintf(format, args...))
}

func (r *headerRun) onDurable(_ uint64, records []log.Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := idOf(records)
	if n := len(r.durable); n > 0 && r.durable[n-1] >= id {
		r.faultf("entry %d is durable after entry %d", id, r.durable[n-1])
	}
	if _, ok := records[0].(*log.Commit); ok {
		if first, ok := r.refusedIn[r.gen]; ok && id > first {
			r.faultf("commit %d is durable in log %d, which refused commit %d",
				id, r.gen, first)
		}
	}
	r.durable = append(r.durable, id)
}

func (r *headerRun) onRefused(records []log.Record, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !strings.Contains(err.Error(), "log file is full") {
		r.faultf("entry %d is refused with %v", idOf(records), err)
		return
	}
	if _, ok := records[0].(*log.Commit); ok {
		if _, ok := r.refusedIn[r.gen]; !ok {
			r.refusedIn[r.gen] = idOf(records)
		}
	}
}

func (r *headerRun) onPrepare(next uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked != 0 {
		r.faultf("the log asks for log %d while it waits for log %d", next, r.asked)
	}
	if next != r.gen+1 {
		r.faultf("log %d asks for log %d", r.gen, next)
	}
	if wait := r.clock.Now().Sub(r.failedAt); !r.failedAt.IsZero() &&
		wait < time.Second {
		r.faultf("the log asks for log %d again after %v", next, wait)
	}
	r.asked = next
	r.asks++
}

func (r *headerRun) onSwitched(gen uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen != r.gen+1 {
		r.faultf("log %d switches to log %d", r.gen, gen)
	}
	r.gen, r.failedAt = gen, time.Time{}
}

// answer answers the last Prepare with a whole file, or with an error.
func (r *headerRun) answer(ready bool) bool {
	GinkgoHelper()
	r.mu.Lock()
	next := r.asked
	r.asked = 0
	if next != 0 && !ready {
		r.failedAt = r.clock.Now()
	}
	r.mu.Unlock()
	if next == 0 {
		return false
	}
	if !ready {
		r.l.Prepared(next, syscall.ENOSPC)
		return true
	}
	Expect(log.Prepare(r.root, next, logSize)).To(Succeed())
	r.l.Prepared(next, nil)
	return true
}

func (r *headerRun) live() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gen
}

func (r *headerRun) counts() (asks, steps, durable int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asks, r.steps, len(r.durable)
}

// taken returns the crash images so far. The Run of the log can take more after a
// hook is removed, as it may already hold the hook.
func (r *headerRun) taken() []headerLogImage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.images)
}

// crash adds the images of a power loss after call.
func (r *headerRun) crash(call string) {
	GinkgoHelper()
	r.mu.Lock()
	defer r.mu.Unlock()
	n := uint64(len(r.images))
	for _, c := range []fault.CrashConfig{
		{},
		{DataSurvivalRate: 1},
		{RunKey: n, DataSurvivalRate: 0.5, TornRate: 0.5, EntrySurvivalRate: 0.5},
	} {
		r.images = append(r.images, headerLogImage{
			disk:    MustSucceed(r.root.Crash(c)),
			durable: len(r.durable),
			name: fmt.Sprintf("image %d after a %s, %v of the bytes kept",
				len(r.images), call, c.DataSurvivalRate),
		})
	}
}

// check returns what each image and each hook did wrong.
func (r *headerRun) check() []string {
	GinkgoHelper()
	r.mu.Lock()
	defer r.mu.Unlock()
	faults := r.faults
	for _, i := range r.images {
		ids, _, err := readHeaderLogs(i.disk)
		switch {
		case err != nil:
			faults = append(faults, fmt.Sprintf("%s: %v", i.name, err))
		case len(ids) < i.durable || len(ids) > len(r.durable):
			faults = append(faults, fmt.Sprintf(
				"%s: %d entries, with %d durable then and %d at the end",
				i.name, len(ids), i.durable, len(r.durable),
			))
		default:
			for n, id := range ids {
				if id != r.durable[n] {
					faults = append(faults, fmt.Sprintf(
						"%s: entry %d at %d, not %d", i.name, id, n, r.durable[n],
					))
					break
				}
			}
		}
	}
	return faults
}

// startHeaderRun starts a log of size bytes and its Run.
func startHeaderRun(size int64) *headerRun {
	GinkgoHelper()
	root := &headerRoot{FS: MustSucceed(fault.New(fault.Config{}))}
	Expect(log.Prepare(root, generation, size)).To(Succeed())
	r := &headerRun{
		root:      root,
		clock:     timetestutil.NewClock(time.Unix(1_000, 0)),
		ran:       make(chan error, 1),
		gen:       generation,
		refusedIn: map[uint64]uint64{},
	}
	r.l = MustSucceed(log.Start(log.Config{
		FS: root,
		Executor: func(f func()) {
			r.mu.Lock()
			r.steps++
			r.mu.Unlock()
			f()
		},
		OnDurable:     r.onDurable,
		OnRefused:     r.onRefused,
		Prepare:       r.onPrepare,
		Clock:         r.clock,
		OnSwitched:    r.onSwitched,
		DB:            db,
		Generation:    generation,
		Sequence:      1,
		DeleteReserve: reserve,
	}))
	ctx, stop := context.WithCancel(context.Background())
	DeferCleanup(stop)
	r.stop = stop
	go func() { r.ran <- r.l.Run(ctx) }()
	Eventually(func() int { asks, _, _ := r.counts(); return asks }).Should(Equal(1))
	return r
}

// close stops the log and checks that its files hold each durable entry and end with a
// clean mark.
func (r *headerRun) close() {
	GinkgoHelper()
	r.stop()
	Eventually(r.ran).Should(Receive(BeNil()))
	r.end()
}

func (r *headerRun) end() {
	GinkgoHelper()
	ids, clean := MustSucceed2(readHeaderLogs(r.root.FS))
	r.mu.Lock()
	defer r.mu.Unlock()
	Expect(ids).To(Equal(r.durable))
	Expect(clean).To(BeTrue(), "the last frame is a clean mark")
}

func headerRunKeys() []any {
	n := Sweep(64, 1024)
	entries := make([]any, 0, n)
	for k := range uint64(n) {
		entries = append(entries, Entry(fmt.Sprintf("run key %d", k), k))
	}
	return entries
}

var _ = Describe("Check: a full disk at the header of the next log file", func() {
	DescribeTable("Should keep the order and each durable entry in each crash image, "+
		"and switch once the disk has room", append([]any{func(runKey uint64) {
		rng := rand.New(rand.NewPCG(runKey, 0x4ead))
		r := startHeaderRun(logSize)
		// Each header write that fails takes images of the next calls.
		left := 0
		r.root.mu.Lock()
		r.root.after = func(call string) {
			r.root.mu.Lock()
			if call == "header" {
				left = 8
			}
			take := left > 0
			left--
			r.root.mu.Unlock()
			if take {
				r.crash(call)
			}
		}
		r.root.before = func(call string) {
			if call != "header" {
				return
			}
			r.mu.Lock()
			r.failedAt = r.clock.Now()
			r.mu.Unlock()
		}
		r.root.mu.Unlock()
		var (
			id   uint64
			acks []log.Ack
		)
		// An entry that does not fit waits for the next log file, so the acks wait
		// while the run answers each Prepare with ready, and moves the clock on to the
		// next ask. Only a Prepare answered false refuses the entry.
		waitAnswering := func(ready func() bool) {
			GinkgoHelper()
			errs := make(chan error, len(acks))
			go func(acks []log.Ack) {
				for _, a := range acks {
					_, err := a.Wait()
					errs <- err
				}
			}(acks)
			for range acks {
				var err error
				for received := false; !received; {
					select {
					case err = <-errs:
						received = true
					case <-time.After(10 * time.Millisecond):
						if !r.answer(ready()) {
							r.clock.Advance(time.Second)
						}
					}
				}
				if err != nil {
					Expect(err).To(MatchError(ContainSubstring("log file is full")))
				}
			}
			acks = nil
		}
		wait := func() {
			GinkgoHelper()
			waitAnswering(func() bool { return rng.IntN(4) > 0 })
		}
		add := func(commit bool, n int) {
			GinkgoHelper()
			id++
			acks = append(acks, r.l.Append(headerEntry(id, commit, n)))
		}
		steps := 40 + rng.IntN(60)
		for range steps {
			switch rng.IntN(8) {
			case 0:
				r.l.Switch()
			case 1:
				r.clock.Advance(time.Duration(100+rng.IntN(1_500)) * time.Millisecond)
			case 2:
				r.answer(rng.IntN(4) > 0)
			case 3:
				r.root.arm(
					1+rng.IntN(3),
					int64(rng.IntN(2))*log.HeaderCopy,
					rng.IntN(log.HeaderSize),
				)
			default:
				for range 1 + rng.IntN(4) {
					n := 64 + 16*rng.IntN(100)
					switch rng.IntN(10) {
					case 0, 1:
						n = logSize/16 + 16*rng.IntN(100)
					case 2:
						n = logSize / 2
					}
					add(rng.IntN(2) == 0, n)
				}
				if rng.IntN(3) > 0 {
					wait()
				}
			}
		}
		if rng.IntN(3) == 0 {
			// The stop comes while entries wait, and an answer can come after it.
			r.stop()
			Eventually(r.ran).Should(Receive(BeNil()))
			wait()
			r.answer(true)
			r.end()
			Expect(r.check()).To(BeEmpty())
			return
		}
		wait()
		// The disk has room again, so an entry and a Switch reach the next log.
		r.root.arm(0, 0, 0)
		live := r.live()
		for range 3 {
			if r.live() > live {
				break
			}
			r.clock.Advance(2 * time.Second)
			r.answer(true)
			r.l.Switch()
			add(false, 64)
			waitAnswering(func() bool { return true })
			r.answer(true)
		}
		Eventually(r.live).Should(BeNumerically(">", live))
		add(true, 64)
		_, err := acks[0].Wait()
		Expect(err).ToNot(HaveOccurred(), "the new log takes a commit")
		r.close()
		Expect(r.check()).To(BeEmpty())
	}}, headerRunKeys()...)...)

	It("Should ask once a second on a disk that stays full, and give each entry its "+
		"own frame with no more allocations", func() {
		const size = 16 << 20
		r := startHeaderRun(size)
		id := uint64(0)
		add := func(commit bool, n int) {
			GinkgoHelper()
			id++
			MustSucceed(r.l.Append(headerEntry(id, commit, n)).Wait())
		}
		allocs := func() float64 {
			e := headerEntry(1, false, 64)
			return testing.AllocsPerRun(200, func() {
				id++
				e.Reset()
				e.Add(&log.Drop{Key: uint32(id)})
				if _, err := r.l.Append(e).Wait(); err != nil {
					panic(err)
				}
			})
		}
		// The slice of durable numbers must not grow in a count.
		r.mu.Lock()
		r.durable = make([]uint64, 0, 1<<14)
		r.mu.Unlock()
		fresh := allocs()
		r.root.arm(1<<30, log.HeaderCopy, 20)
		for range 3 {
			add(true, log.MaxFrame/4-log.BlockSize)
		}
		r.answer(true)
		start, _, _ := r.counts()
		const seconds = 60
		for range seconds * 10 {
			add(true, 64)
			r.answer(true)
			r.clock.Advance(100 * time.Millisecond)
		}
		asks, steps, durable := r.counts()
		Expect(asks - start).To(BeNumerically("<=", seconds))
		Expect(asks - start).To(BeNumerically(">=", seconds*3/4))
		Expect(steps).To(BeNumerically("<=", 2*(durable+2*asks)))
		failed := r.root.failures()
		Expect(failed).To(BeNumerically("~", asks-start, 2))
		full := allocs()
		Expect(r.live()).To(BeEquivalentTo(generation))
		r.close()
		if !raceEnabled {
			Expect(full).To(Equal(fresh), "the allocations of one entry")
		}
		AddReportEntry("allocations of one entry", fmt.Sprint(fresh, full))
		r.root.mu.Lock()
		Expect(r.root.removed).To(Equal(failed))
		r.root.mu.Unlock()
		Expect(r.check()).To(BeEmpty())
	})

	It("Should keep each durable entry when the power fails while Prepare writes the "+
		"zeros of the next log", func() {
		r := startHeaderRun(logSize)
		MustSucceed(r.l.Append(headerEntry(1, true, 64)).Wait())
		setHooks := func(hook func(call string)) {
			r.root.mu.Lock()
			defer r.root.mu.Unlock()
			r.root.before, r.root.after = hook, hook
		}
		setHooks(func(call string) {
			if call == "write" {
				for range 8 {
					r.crash(call)
				}
			}
		})
		Expect(r.answer(true)).To(BeTrue())
		setHooks(nil)
		short := 0
		for _, i := range r.taken() {
			if MustSucceed(i.disk.Exists(log.Name(generation + 1))) {
				if _, size := headerLogBytes(i.disk, generation+1); size < logSize {
					short++
				}
			}
		}
		Expect(short).To(BeNumerically(">", 0), "images with a short next log")
		MustSucceed(r.l.Append(headerEntry(2, true, 64)).Wait())
		r.close()
		Expect(r.check()).To(BeEmpty())
	})

	It("Should keep a Switch that waits while the header fails, take no step until "+
		"work comes, and switch once the next file is ready", func() {
		r := startHeaderRun(logSize)
		r.root.arm(1, log.HeaderCopy, 0)
		MustSucceed(r.l.Append(headerEntry(1, true, 64)).Wait())
		r.answer(true)
		r.l.Switch()
		Eventually(r.root.failures).Should(Equal(1))
		settled := -1
		Eventually(func() bool {
			_, steps, _ := r.counts()
			same := steps == settled
			settled = steps
			return same
		}).WithPolling(50 * time.Millisecond).Should(BeTrue())
		Consistently(func() int { _, steps, _ := r.counts(); return steps }).
			WithTimeout(200 * time.Millisecond).Should(Equal(settled))
		r.clock.Advance(time.Second)
		MustSucceed(r.l.Append(headerEntry(2, true, 64)).Wait())
		Eventually(func() bool { return r.answer(true) }).Should(BeTrue())
		// No entry comes after the answer: the waiting Switch alone switches.
		Eventually(r.live).Should(BeEquivalentTo(generation + 1))
		MustSucceed(r.l.Append(headerEntry(3, true, 64)).Wait())
		Expect(walkLog(logBytes(r.root.FS, generation+1), generation+1)).
			ToNot(BeEmpty())
		r.close()
		Expect(r.check()).To(BeEmpty())
	})

	DescribeTable(
		"Should answer each entry and end with a clean mark when Close comes "+
			"at a call of the failed switch",
		func(call string, nth int, bySwitch bool) {
			r := startHeaderRun(logSize)
			r.root.arm(1, log.HeaderCopy, 8)
			MustSucceed(r.l.Append(headerEntry(1, true, 64)).Wait())
			held, release := make(chan struct{}), make(chan struct{})
			Expect(r.answer(true)).To(BeTrue())
			seen := 0
			r.root.mu.Lock()
			r.root.before = func(c string) {
				if c == call {
					if seen++; seen == nth {
						close(held)
						<-release
					}
				}
			}
			r.root.after = r.crash
			r.root.mu.Unlock()
			var acks []log.Ack
			if bySwitch {
				r.l.Switch()
			} else {
				// The second commit passes three quarters, so the log switches first.
				acks = append(
					acks,
					r.l.Append(headerEntry(2, true, logSize/2)),
					r.l.Append(headerEntry(3, false, logSize/4)),
				)
			}
			Eventually(held).Should(BeClosed())
			acks = append(acks, r.l.Append(headerEntry(4, true, 64)))
			r.stop()
			Consistently(r.ran).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
			close(release)
			Eventually(r.ran).Should(Receive(BeNil()))
			for _, a := range acks {
				if _, err := a.Wait(); err != nil {
					Expect(err).To(Or(
						MatchError(ContainSubstring("log file is full")),
						MatchError(log.ErrClosed),
					))
				}
			}
			Expect(r.root.failures()).To(Equal(1))
			r.end()
			Expect(r.check()).To(BeEmpty())
		},
		Entry("the first header copy, by a Switch", "header", 1, true),
		Entry("the second header copy, by a Switch", "header", 2, true),
		Entry("the removal, by a Switch", "remove", 1, true),
		Entry("the directory sync, by a Switch", "syncdir", 1, true),
		Entry("the first header copy, by an entry", "header", 1, false),
		Entry("the second header copy, by an entry", "header", 2, false),
		Entry("the removal, by an entry", "remove", 1, false),
		Entry("the directory sync, by an entry", "syncdir", 1, false),
	)
})
