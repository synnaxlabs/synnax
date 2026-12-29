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
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	// reserve is the delete reserve of each log under test, smaller than the default so
	// that a log fills in fewer and smaller entries.
	reserve = 64 << 10
	logSize = 8 * reserve
	full    = "does not fit in log 3: log file is full"
)

// goExec runs each step of a log owner on a new goroutine, as production does.
func goExec(f func()) { go f() }

func noDurable(uint64, []log.Record) {}

func noRefused([]log.Record, error) {}

// durables collects what a log hands its OnDurable hook.
type durables struct {
	mu      sync.Mutex
	seqs    []uint64
	records [][]log.Record
	refused []error
	failed  []error
	covered []uint64
}

func (d *durables) onCovered(seq uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.covered = append(d.covered, seq)
}

func (d *durables) coverage() []uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]uint64(nil), d.covered...)
}

func (d *durables) onRefused(_ []log.Record, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refused = append(d.refused, err)
}

func (d *durables) refusals() []error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]error(nil), d.refused...)
}

func (d *durables) onFailed(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failed = append(d.failed, err)
}

func (d *durables) failures() []error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]error(nil), d.failed...)
}

func (d *durables) on(seq uint64, records []log.Record) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seqs = append(d.seqs, seq)
	d.records = append(d.records, records)
}

func (d *durables) get() ([]uint64, [][]log.Record) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]uint64(nil), d.seqs...), append([][]log.Record(nil), d.records...)
}

// bigEntry returns an entry of n bytes, a multiple of 8, that holds no Commit.
func bigEntry(n int) *log.Entry {
	GinkgoHelper()
	var e log.Entry
	e.Add(&log.Replace{Pointers: make([]log.Pointer, (n-48)/40)})
	return fill(&e, n)
}

// commitEntry returns an entry of n bytes, a multiple of 8, that holds a Commit.
func commitEntry(n int) *log.Entry {
	GinkgoHelper()
	var e log.Entry
	e.Add(&log.Commit{Samples: 1, Slots: make([]log.Slot, (n-48)/16)})
	return fill(&e, n)
}

// deleteEntry returns an entry of n bytes, a multiple of 8, of a Drop and Restarts,
// which may use the delete reserve.
func deleteEntry(n int) *log.Entry {
	GinkgoHelper()
	return fill(of(&log.Drop{Key: 1}), n)
}

// fill adds Restart records of 8 bytes to e until it is n bytes long.
func fill(e *log.Entry, n int) *log.Entry {
	GinkgoHelper()
	for range (n - len(e.Bytes())) / 8 {
		e.Add(&log.Restart{})
	}
	Expect(e.Bytes()).To(HaveLen(n))
	return e
}

func of(records ...log.Record) *log.Entry {
	var e log.Entry
	for _, r := range records {
		e.Add(r)
	}
	return &e
}

var logName = log.Name(generation)

// fileBytes returns the bytes of the log file in fs.
func fileBytes(fs xfs.FS) []byte {
	GinkgoHelper()
	return logBytes(fs, generation)
}

// logBytes returns the bytes of the file of the log of gen in fs.
func logBytes(fs xfs.FS, gen uint64) []byte {
	GinkgoHelper()
	f := MustSucceed(fs.Open(log.Name(gen), os.O_RDONLY))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	b := make([]byte, MustSucceed(f.Stat()).Size())
	Expect(f.ReadAt(b, 0)).To(Equal(len(b)))
	return b
}

// walk returns the frames of a log file in order. It looks for each next frame at the
// end of the last one, then at the next block boundary, and checks the sequence and the
// link of each.
func walk(b []byte) []log.Frame {
	GinkgoHelper()
	return walkLog(b, generation)
}

// walkLog returns the frames of the file of the log of gen, as walk does.
func walkLog(b []byte, gen uint64) []log.Frame {
	GinkgoHelper()
	h := MustSucceed(log.DecodeHeader(b, db, gen, 0))
	var (
		frames []log.Frame
		at     = int64(log.FramesStart)
		seq    = h.Sequence
		link   = binary.LittleEndian.Uint32(b[60:])
	)
	for {
		f, err := log.DecodeFrame(b[at:], db, gen, uint64(at))
		if err != nil {
			aligned := (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
			if aligned == at {
				return frames
			}
			at = aligned
			if f, err = log.DecodeFrame(b[at:], db, gen, uint64(at)); err != nil {
				return frames
			}
		}
		Expect(f.Sequence).To(Equal(seq), "frame at %d", at)
		Expect(f.PrevCRC).To(Equal(link), "frame at %d", at)
		frames = append(frames, f)
		seq += uint64(f.Count)
		link = f.CRC
		at += int64(f.Size())
	}
}

// writes returns the offsets of the frame writes that ops record after the second
// header copy.
func writes(ops []string) []int64 {
	var out []int64
	for i, op := range ops {
		if op == fmt.Sprintf(
			"write %s %d %d",
			logName,
			log.HeaderCopy,
			log.HeaderSize,
		) {
			out = nil
			ops = ops[i+1:]
			break
		}
	}
	for _, op := range ops {
		var (
			name string
			off  int64
			n    int
		)
		if _, err := fmt.Sscanf(op, "write %s %d %d", &name, &off, &n); err == nil &&
			off >= log.FramesStart {
			out = append(out, off)
		}
	}
	return out
}

var _ = Describe("Log", func() {
	It("Should name a log by its generation in 16 hex digits", func() {
		Expect(log.Name(0xAB)).To(Equal("00000000000000ab.log"))
	})

	DescribeTable(
		"Should refuse a config with a field that is not set or not valid",
		func(change func(*log.Config), field string) {
			cfg := log.Config{
				FS:         xfs.NewMem(),
				Executor:   goExec,
				OnDurable:  noDurable,
				OnRefused:  noRefused,
				Prepare:    func(uint64) {},
				OnSwitched: func(uint64) {},
				Generation: 1,
				Sequence:   1,
			}
			change(&cfg)
			Expect(log.Start(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("file system", func(c *log.Config) { c.FS = nil }, "fs"),
		Entry("durable hook", func(c *log.Config) { c.OnDurable = nil }, "on_durable"),
		Entry("refused hook", func(c *log.Config) { c.OnRefused = nil }, "on_refused"),
		Entry("prepare hook", func(c *log.Config) { c.Prepare = nil }, "prepare"),
		Entry(
			"switched hook",
			func(c *log.Config) { c.OnSwitched = nil },
			"on_switched",
		),
		Entry("generation", func(c *log.Config) { c.Generation = 0 }, "generation"),
		Entry("sequence", func(c *log.Config) { c.Sequence = 0 }, "sequence"),
		Entry(
			"negative delete reserve",
			func(c *log.Config) { c.DeleteReserve = -log.BlockSize },
			"delete_reserve",
		),
		Entry(
			"delete reserve under the smallest",
			func(c *log.Config) {
				c.DeleteReserve = log.MinDeleteReserve - log.BlockSize
			},
			"delete_reserve",
		),
		Entry(
			"delete reserve past the largest",
			func(c *log.Config) {
				c.DeleteReserve = log.MaxDeleteReserve + log.BlockSize
			},
			"delete_reserve",
		),
		Entry(
			"delete reserve so large that 8 times it overflows",
			func(c *log.Config) { c.DeleteReserve = 1 << 60 },
			"delete_reserve",
		),
		Entry(
			"delete reserve of part of a block",
			func(c *log.Config) { c.DeleteReserve = log.MinDeleteReserve + 1 },
			"delete_reserve",
		),
		Entry(
			"negative prepare retry",
			func(c *log.Config) { c.PrepareRetry = -time.Second },
			"prepare_retry",
		),
	)

	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				fs    *opfs.FS
				l     *log.Log
				ran   chan error
				steps chan struct{}
				hook  *durables
				// prepare answers each Prepare of the log under test.
				prepare func(next uint64)
				// after is the After of the log under test.
				after chan struct{}
				// stop ends the context of the Run of the log under test.
				stop context.CancelFunc
			)

			start := func(size int64, sequence uint64) {
				GinkgoHelper()
				Expect(log.Prepare(fs, generation, size)).To(Succeed())
				steps = make(chan struct{}, 1<<16)
				hook = &durables{}
				l = MustSucceed(log.Start(log.Config{
					FS: fs,
					Executor: func(f func()) {
						steps <- struct{}{}
						go f()
					},
					OnDurable:     hook.on,
					OnRefused:     hook.onRefused,
					OnCovered:     hook.onCovered,
					OnFailed:      hook.onFailed,
					Prepare:       func(next uint64) { prepare(next) },
					OnSwitched:    func(uint64) {},
					DB:            db,
					Generation:    generation,
					Sequence:      sequence,
					DeleteReserve: reserve,
					PrevCRC:       0xBEEF,
					After:         after,
				}))
			}

			open := func(size int64) {
				GinkgoHelper()
				start(size, 5)
				ran = make(chan error, 1)
				ctx, cancel := context.WithCancel(context.Background())
				stop = cancel
				go func() { ran <- l.Run(ctx) }()
				DeferCleanup(cancel)
			}

			closeLog := func() {
				GinkgoHelper()
				stop()
				Eventually(ran).Should(Receive(BeNil()))
			}

			BeforeEach(func() {
				after = nil
				fs = opfs.New(makeFS(), "write", "sync", "syncdir")
				prepare = func(next uint64) { l.Prepared(next, errors.New("no space")) }
			})

			Describe("Prepare", func() {
				It("Should make a synced file of zeros and sync its entry", func() {
					Expect(log.Prepare(fs, generation, 3<<20)).To(Succeed())
					Expect(fileBytes(fs)).To(Equal(make([]byte, 3<<20)))
					Expect(fs.Ops()).To(HaveExactElements(
						"write "+logName+" 0 1048576",
						"write "+logName+" 1048576 1048576",
						"write "+logName+" 2097152 1048576",
						"sync "+logName,
						"syncdir ",
					))
				})

				DescribeTable("Should remove its file when a write or the sync fails",
					func(fail func(error)) {
						fault := errors.New("no space left on device")
						fail(fault)
						Expect(log.Prepare(fs, generation, 3<<20)).To(MatchError(fault))
						Expect(MustSucceed(fs.Exists(logName))).To(BeFalse())
					},
					Entry("a write", func(err error) { fs.FailWrite(err) }),
					Entry("the sync", func(err error) { fs.FailSync(logName, err) }),
				)
			})

			DescribeTable(
				"Should refuse a log file that is not a whole number of blocks, or "+
					"that ends its commits before its switch",
				func(size int64) {
					Expect(log.Prepare(fs, generation, size)).To(Succeed())
					Expect(log.Start(log.Config{
						FS:            fs,
						Executor:      goExec,
						OnDurable:     noDurable,
						OnRefused:     noRefused,
						Prepare:       func(uint64) {},
						OnSwitched:    func(uint64) {},
						Generation:    generation,
						Sequence:      1,
						DeleteReserve: reserve,
					})).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("is not a whole number of blocks")),
					))
				},
				Entry("too small", int64(logSize-log.BlockSize)),
				Entry("not whole blocks", int64(logSize+100)),
			)

			It("Should write and sync both header copies at start, with the size of "+
				"the file", func() {
				open(logSize)
				DeferCleanup(closeLog)
				b := fileBytes(fs)
				want := log.Header{
					DB:         db,
					Generation: generation,
					Sequence:   5,
					Size:       logSize,
					PrevCRC:    0xBEEF,
				}
				Expect(log.DecodeHeader(b, db, generation, 0)).To(Equal(want))
				Expect(log.DecodeHeader(b[log.HeaderCopy:], db, generation,
					log.HeaderCopy)).To(Equal(want))
				Expect(fs.Ops()[len(fs.Ops())-1]).To(Equal("sync " + logName))
			})

			DescribeTable(
				"Should resume a log where recovery left it, write nothing until an "+
					"entry, and start its first frame at a block boundary",
				func(end, at int64) {
					Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
					before := len(fs.Ops())
					l = MustSucceed(log.Resume(log.Config{
						FS:            fs,
						Executor:      goExec,
						OnDurable:     noDurable,
						OnRefused:     noRefused,
						Prepare:       func(uint64) {},
						OnSwitched:    func(uint64) {},
						DB:            db,
						Generation:    generation,
						Sequence:      1,
						DeleteReserve: reserve,
					}, log.Position{End: end, Sequence: 9, PrevCRC: 0xABCD}))
					Expect(fs.Ops()).To(HaveLen(before))
					ran = make(chan error, 1)
					ctx, cancel := context.WithCancel(context.Background())
					stop = cancel
					go func() { ran <- l.Run(ctx) }()
					DeferCleanup(cancel)
					DeferCleanup(closeLog)
					Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(9)))
					Expect(writes(fs.Ops()[before:])).To(SatisfyAll(
						ContainElement(at),
						HaveEach(BeNumerically(">=", at)),
					))
					f := MustSucceed(
						log.DecodeFrame(fileBytes(fs)[at:], db, generation, uint64(at)),
					)
					Expect(f.Sequence).To(Equal(uint64(9)))
					Expect(f.PrevCRC).To(Equal(uint32(0xABCD)))
					Expect(f.Entries).To(Equal(entryOf(&log.Drop{Key: 1})))
				},
				Entry(
					"at a block boundary",
					int64(log.FramesStart),
					int64(log.FramesStart),
				),
				Entry(
					"inside a block",
					int64(log.FramesStart+100),
					int64(log.FramesStart+log.BlockSize),
				),
			)

			It(
				"Should ack an entry with its sequence once its frame is synced",
				func() {
					open(logSize)
					DeferCleanup(closeLog)
					entry := entryOf(&log.Drop{Key: 3})
					Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(5)))
					ops := fs.Ops()
					at := len(ops) - 1
					want := fmt.Sprintf("write %s 8192 %d", logName, 32+len(entry))
					for ops[at] != want {
						at--
					}
					Expect(ops[at+1]).To(Equal("sync " + logName))
					f := walk(fileBytes(fs))[0]
					Expect(f.Count).To(Equal(uint32(1)))
					Expect(f.Entries).To(Equal(entry))
				},
			)

			It(
				"Should hand each synced entry's records to its hook in log order, "+
					"before its ack",
				func() {
					open(logSize)
					DeferCleanup(closeLog)
					fs.Hold()
					first := l.Append(of(&log.Drop{Key: 1}))
					Eventually(fs.Held()).Should(Receive())
					second := l.Append(of(&log.Drop{Key: 2}, &log.Intent{Key: 2}))
					third := l.Append(of(&log.Restart{}))
					Expect(hook.get()).To(BeEmpty())
					fs.Free()
					Expect(first.Wait()).To(Equal(uint64(5)))
					seqs, _ := hook.get()
					Expect(seqs).To(ContainElement(uint64(5)))
					Expect(second.Wait()).To(Equal(uint64(6)))
					Expect(third.Wait()).To(Equal(uint64(7)))
					seqs, records := hook.get()
					Expect(seqs).To(Equal([]uint64{5, 6, 7}))
					Expect(records).To(Equal([][]log.Record{
						{&log.Drop{Key: 1}},
						{&log.Drop{Key: 2}, &log.Intent{Key: 2}},
						{&log.Restart{}},
					}))
				},
			)

			It(
				"Should hand no record of a frame whose sync failed to its hook",
				func() {
					open(logSize)
					fs.FailSync(logName, errors.New("disk fault"))
					Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().
						To(MatchError(ContainSubstring("disk fault")))
					Expect(hook.get()).To(BeEmpty())
					stop()
					Eventually(
						ran,
					).Should(Receive(MatchError(ContainSubstring("disk fault"))))
				},
			)

			It("Should hand a failed sync of an idle mark to OnFailed once, with no "+
				"entry to refuse", func() {
				start(logSize, 5)
				ctx, cancel := context.WithCancel(context.Background())
				DeferCleanup(cancel)
				ran = make(chan error, 1)
				go func() { ran <- l.Run(ctx) }()
				fault := errors.New("disk fault")
				release := fs.Hold()
				acked := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				// The held sync of the frame already passed its fault check, so only
				// the mark after it fails.
				fs.FailSync(logName, fault)
				fs.Unhold()
				release <- struct{}{}
				Expect(acked.Wait()).To(Equal(uint64(5)))
				failed := SatisfyAll(MatchError(fault), MatchError(log.ErrSyncFailed))
				Eventually(hook.failures).Should(ConsistOf(failed))
				Expect(hook.refusals()).To(BeEmpty())
				cancel()
				Eventually(ran).Should(Receive(MatchError(fault)))
				Expect(hook.failures()).To(ConsistOf(failed))
			})

			It("Should run each step of the owner on its executor", func() {
				open(logSize)
				DeferCleanup(closeLog)
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(5)))
				Eventually(steps).Should(Receive())
				Eventually(func() []int64 { return writes(fs.Ops()) }).
					Should(HaveLen(2))
				Consistently(steps).ShouldNot(Receive())
			})

			It("Should run each step of the owner on the goroutine of Run without an "+
				"executor", func() {
				Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
				hook = &durables{}
				l = MustSucceed(log.Start(log.Config{
					FS:            fs,
					OnDurable:     hook.on,
					OnRefused:     hook.onRefused,
					Prepare:       func(next uint64) { prepare(next) },
					OnSwitched:    func(uint64) {},
					DB:            db,
					Generation:    generation,
					Sequence:      5,
					DeleteReserve: reserve,
				}))
				ran = make(chan error, 1)
				ctx, cancel := context.WithCancel(context.Background())
				stop = cancel
				go func() { ran <- l.Run(ctx) }()
				DeferCleanup(cancel)
				DeferCleanup(closeLog)
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(5)))
				Expect(l.Append(of(&log.Drop{Key: 4})).Wait()).To(Equal(uint64(6)))
			})

			It("Should keep a copy of an entry that the caller resets", func() {
				open(logSize)
				DeferCleanup(closeLog)
				fs.Hold()
				first := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				e := of(&log.Drop{Key: 2})
				second := l.Append(e)
				e.Reset()
				e.Add(&log.Drop{Key: 9})
				fs.Free()
				Expect(first.Wait()).To(Equal(uint64(5)))
				Expect(second.Wait()).To(Equal(uint64(6)))
				Expect(decodeAll(walk(fileBytes(fs))[1].Entries)).
					To(Equal([]any{log.Drop{Key: 2}}))
			})

			It("Should mark an isolated frame at the next block, and pack the next "+
				"frame after the mark", func() {
				open(logSize)
				DeferCleanup(closeLog)
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(5)))
				Eventually(func() []int64 { return writes(fs.Ops()) }).
					Should(Equal([]int64{8_192, 12_288}))
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(6)))
				Eventually(func() []int64 { return writes(fs.Ops()) }).
					Should(Equal([]int64{8_192, 12_288, 12_320, 16_384}))
				frames := walk(fileBytes(fs))
				Expect(frames).To(HaveLen(4))
				Expect(frames[1].Count).To(BeZero())
				Expect(frames[1].Sequence).To(Equal(uint64(6)))
			})

			It("Should mark each frame of an appender that appends again as each "+
				"frame is acked", func() {
				open(logSize)
				DeferCleanup(closeLog)
				const n = 40
				for i := range n {
					Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).
						To(Equal(uint64(5 + i)))
				}
				Eventually(func() []log.Frame { return walk(fileBytes(fs)) }).
					Should(HaveLen(2 * n))
				for i, f := range walk(fileBytes(fs)) {
					Expect(f.Count).To(Equal(uint32(1-i%2)), "frame %d", i)
				}
			})

			It("Should write every entry queued during a sync as one frame", func() {
				open(logSize)
				DeferCleanup(closeLog)
				fs.Hold()
				first := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				second := l.Append(of(&log.Drop{Key: 2}))
				third := l.Append(of(&log.Drop{Key: 3}))
				fs.Free()
				Expect(first.Wait()).To(Equal(uint64(5)))
				Expect(second.Wait()).To(Equal(uint64(6)))
				Expect(third.Wait()).To(Equal(uint64(7)))
				frames := walk(fileBytes(fs))
				Expect(frames[0].Count).To(Equal(uint32(1)))
				Expect(frames[1].Count).To(Equal(uint32(2)))
				Expect(decodeAll(frames[1].Entries)).To(Equal([]any{log.Drop{Key: 2}}))
			})

			It("Should cover the entries before a frame at a block start, only those "+
				"before the frame whose block a frame shares, and all at a mark", func() {
				open(logSize)
				DeferCleanup(closeLog)
				release := fs.Hold()
				a := l.Append(of(&log.Drop{Key: 3}))
				Eventually(fs.Held()).Should(Receive())
				b := l.Append(of(&log.Drop{Key: 3}))
				release <- struct{}{}
				Expect(a.Wait()).To(Equal(uint64(5)))
				Eventually(fs.Held()).Should(Receive())
				c := l.Append(of(&log.Drop{Key: 3}))
				fs.Free()
				Expect(b.Wait()).To(Equal(uint64(6)))
				Expect(c.Wait()).To(Equal(uint64(7)))
				Eventually(hook.coverage).Should(Equal([]uint64{5, 5, 7, 8}))
			})

			It("Should start a frame at the next block when its block holds a "+
				"confirmed frame", func() {
				open(logSize)
				DeferCleanup(closeLog)
				size := int64(32 + len(entryOf(&log.Drop{Key: 3})))
				release := fs.Hold()
				a := l.Append(of(&log.Drop{Key: 3}))
				Eventually(fs.Held()).Should(Receive())
				b := l.Append(of(&log.Drop{Key: 3}))
				Eventually(release).Should(BeSent(struct{}{}))
				Expect(a.Wait()).To(Equal(uint64(5)))
				Eventually(fs.Held()).Should(Receive())
				c := l.Append(of(&log.Drop{Key: 3}))
				fs.Free()
				Expect(b.Wait()).To(Equal(uint64(6)))
				Expect(c.Wait()).To(Equal(uint64(7)))
				Expect(writes(fs.Ops())[:3]).
					To(Equal([]int64{8_192, 8_192 + size, 12_288}))
			})

			It("Should split a batch larger than a frame into frames", func() {
				open(32 << 20)
				DeferCleanup(closeLog)
				fs.Hold()
				first := l.Append(of(&log.Restart{}))
				Eventually(fs.Held()).Should(Receive())
				second := l.Append(bigEntry(10 << 20))
				third := l.Append(bigEntry(10 << 20))
				fs.Free()
				Expect(first.Wait()).To(Equal(uint64(5)))
				Expect(second.Wait()).To(Equal(uint64(6)))
				Expect(third.Wait()).To(Equal(uint64(7)))
				frames := walk(fileBytes(fs))
				Expect(frames[1].Count).To(Equal(uint32(1)))
				Expect(frames[2].Count).To(Equal(uint32(1)))
			})

			DescribeTable("Should stop an entry at the delete reserve, and take a "+
				"delete there", func(fenced func(n int) *log.Entry) {
				open(logSize)
				DeferCleanup(closeLog)
				n := logSize - reserve - log.FramesStart - 24
				Expect(l.Append(fenced(n)).Wait()).Error().
					To(MatchError(ContainSubstring(full)))
				Expect(hook.refusals()).
					To(HaveExactElements(MatchError(ContainSubstring("log file is full"))))
				Expect(l.Append(deleteEntry(n)).Wait()).To(Equal(uint64(5)))
				Expect(hook.refusals()).To(HaveLen(1))
			},
				Entry("a Commit", commitEntry),
				Entry("a Replace", bigEntry),
				Entry("a Create", func(n int) *log.Entry {
					return fill(of(&log.Create{Segment: 1, Key: 1, Clock: 1}), n)
				}),
				Entry("a Reserve", func(n int) *log.Entry {
					return fill(of(&log.Reserve{}), n)
				}),
				Entry("a Check", func(n int) *log.Entry {
					return fill(of(&log.Check{Segment: 1}), n)
				}),
				Entry("a Seal", func(n int) *log.Entry {
					return fill(of(&log.Seal{Segment: 1, Length: 8}), n)
				}),
			)

			It("Should take a Commit of the entry limit in the smallest log", func() {
				open(log.MinFileSizeAt(reserve))
				DeferCleanup(closeLog)
				e := commitEntry(int(log.EntryLimitAt(reserve)))
				Expect(l.Append(e).Wait()).To(Equal(uint64(5)))
				Expect(hook.refusals()).To(BeEmpty())
			})

			DescribeTable("Should take an entry of deletes or Restarts in the delete "+
				"reserve", func(r log.Record) {
				open(logSize)
				DeferCleanup(closeLog)
				n := logSize - reserve - log.FramesStart - 24
				Expect(l.Append(fill(of(r), n)).Wait()).To(Equal(uint64(5)))
				Expect(hook.refusals()).To(BeEmpty())
			},
				Entry("a Tombstone", &log.Tombstone{Key: 1, Start: 1, End: 2}),
				Entry("an Intent", &log.Intent{Key: 1}),
				Entry("a Drop", &log.Drop{Key: 1}),
				Entry("a Restart", &log.Restart{}),
			)

			It("Should take the Seal of a delete in the delete reserve", func() {
				open(logSize)
				DeferCleanup(closeLog)
				n := logSize - reserve - log.FramesStart - 24
				var e log.Entry
				e.AddDeleteSeal(&log.Seal{Segment: 1, Length: 8})
				Expect(l.Append(fill(&e, n)).Wait()).To(Equal(uint64(5)))
				Expect(hook.refusals()).To(BeEmpty())
			})

			It("Should take a delete in the delete reserve from an entry reset after "+
				"a Commit", func() {
				open(logSize)
				DeferCleanup(closeLog)
				n := logSize - reserve - log.FramesStart - 24
				e := commitEntry(64)
				e.Reset()
				e.Add(&log.Drop{Key: 1})
				Expect(l.Append(fill(e, n)).Wait()).To(Equal(uint64(5)))
			})

			It("Should take an entry that fits in a log that cannot switch after the "+
				"frame before it", func() {
				open(logSize)
				DeferCleanup(closeLog)
				fs.Hold()
				first := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				half := l.Append(deleteEntry(logSize / 2))
				quarter := l.Append(deleteEntry(logSize / 4))
				fs.Free()
				Expect(first.Wait()).To(Equal(uint64(5)))
				Expect(half.Wait()).To(Equal(uint64(6)))
				Expect(quarter.Wait()).To(Equal(uint64(7)))
				Expect(hook.refusals()).To(BeEmpty())
			})

			It("Should report an entry refused at once to OnRefused", func() {
				open(logSize)
				closeLog()
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).Error().
					To(MatchError(log.ErrClosed))
				Expect(hook.refusals()).
					To(HaveExactElements(MatchError(log.ErrClosed)))
			})

			It("Should refuse the first Commit that does not fit and each later one, "+
				"after the acks of the entries ahead of each", func() {
				open(logSize)
				DeferCleanup(closeLog)
				release := fs.Hold()
				// A failed check must not leave a sync held for closeLog.
				DeferCleanup(fs.Free)
				first := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				small := l.Append(commitEntry(64))
				big := l.Append(
					commitEntry(logSize - reserve - log.FramesStart),
				)
				later := l.Append(commitEntry(64))
				refused := make(chan error, 1)
				go func() {
					_, err := big.Wait()
					refused <- err
				}()
				Eventually(release).Should(BeSent(struct{}{}))
				Expect(first.Wait()).To(Equal(uint64(5)))
				Eventually(fs.Held()).Should(Receive())
				Consistently(refused).ShouldNot(Receive())
				fs.Unhold()
				Eventually(release).Should(BeSent(struct{}{}))
				Expect(small.Wait()).To(Equal(uint64(6)))
				Eventually(refused).Should(Receive(
					MatchError(ContainSubstring("log file is full")),
				))
				Expect(later.Wait()).Error().
					To(MatchError(ContainSubstring("log file is full")))
			})

			It("Should mark the frame acked ahead of an entry that does not fit, once "+
				"the log refuses that entry", func() {
				open(logSize)
				DeferCleanup(closeLog)
				release := fs.Hold()
				// A failed check must not leave a sync held for closeLog.
				DeferCleanup(fs.Free)
				first := l.Append(of(&log.Drop{Key: 1}))
				Eventually(fs.Held()).Should(Receive())
				big := l.Append(commitEntry(logSize - reserve - log.FramesStart))
				fs.Unhold()
				Eventually(release).Should(BeSent(struct{}{}))
				Expect(first.Wait()).To(Equal(uint64(5)))
				Expect(big.Wait()).Error().
					To(MatchError(ContainSubstring("log file is full")))
				Eventually(hook.coverage).Should(Equal([]uint64{5, 6}))
			})

			It("Should refuse an entry larger than a frame", func() {
				// The file has room for the entry, so only the frame limit refuses it.
				open(17 << 20)
				DeferCleanup(closeLog)
				Expect(l.Append(bigEntry(log.MaxFrame)).Wait()).Error().
					To(MatchError(ContainSubstring(full)))
			})

			DescribeTable(
				"Should fail every entry after a failed sync, until a restart, "+
					"and keep running",
				func(fail func(error)) {
					open(logSize)
					fault := errors.New("disk fault")
					fail(fault)
					Expect(
						l.Append(of(&log.Drop{Key: 1})).Wait(),
					).Error().
						To(SatisfyAll(
							MatchError(fault),
							MatchError(log.ErrSyncFailed),
							MatchError(
								ContainSubstring("no entry is durable until a restart"),
							),
						))
					fail(nil)
					Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().
						To(SatisfyAll(MatchError(fault), MatchError(log.ErrSyncFailed)))
					Consistently(ran).ShouldNot(Receive())
					stop()
					Eventually(ran).Should(Receive(MatchError(fault)))
				},
				Entry("sync", func(err error) { fs.FailSync(logName, err) }),
			)

			It(
				"Should refuse the frame of a failed write, and write the next frame at "+
					"its offset",
				func() {
					open(logSize)
					DeferCleanup(closeLog)
					fault := errors.New("disk full")
					fs.FailWrite(fault)
					Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().
						To(MatchError(fault))
					fs.FailWrite(nil)
					Expect(l.Append(of(&log.Drop{Key: 2})).Wait()).To(Equal(uint64(5)))
					var entries []uint64
					for _, f := range walk(fileBytes(fs)) {
						if f.Count > 0 {
							entries = append(entries, f.Sequence)
						}
					}
					Expect(entries).To(Equal([]uint64{5}))
				},
			)

			DescribeTable(
				"Should refuse each entry of a step after the failed write of a "+
					"frame ahead of it",
				func(size, first, second int64) {
					Expect(log.Prepare(fs, generation, size)).To(Succeed())
					Expect(log.Prepare(fs, generation+1, size)).To(Succeed())
					fault := errors.New("disk full")
					var (
						l       *log.Log
						durable []uint64
					)
					l = MustSucceed(log.Start(log.Config{
						FS:       fs,
						Executor: goExec,
						OnDurable: func(seq uint64, _ []log.Record) {
							durable = append(durable, seq)
						},
						// The disk frees space once the log refuses the first
						// frame.
						OnRefused: func([]log.Record, error) { fs.FailWrite(nil) },
						Prepare: func(next uint64) {
							if next == generation+1 {
								l.Prepared(next, nil)
							}
						},
						OnSwitched:    func(uint64) {},
						DB:            db,
						Generation:    generation,
						Sequence:      5,
						DeleteReserve: reserve,
					}))
					a := l.Append(bigEntry(int(first)))
					b := l.Append(commitEntry(int(second)))
					fs.FailWrite(fault)
					ctx, cancel := context.WithCancel(context.Background())
					DeferCleanup(cancel)
					ran := make(chan error, 1)
					go func() { ran <- l.Run(ctx) }()
					Expect(a.Wait()).Error().To(MatchError(fault))
					Expect(b.Wait()).Error().To(MatchError(fault))
					cancel()
					Eventually(ran).Should(Receive(BeNil()))
					Expect(durable).To(BeEmpty())
				},
				Entry(
					"a frame past MaxFrame",
					int64(64<<20),
					int64(9<<20),
					int64(9<<20),
				),
				Entry(
					"a switch to the next log",
					int64(logSize),
					int64(100<<10),
					int64(300<<10),
				),
			)

			It("Should write queued entries and a clean mark once the context of Run "+
				"ends, then refuse entries", func() {
				open(logSize)
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(5)))
				closeLog()
				frames := walk(fileBytes(fs))
				last := frames[len(frames)-1]
				Expect(last.Clean).To(BeTrue())
				Expect(last.Sequence).To(Equal(uint64(6)))
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().
					To(MatchError(log.ErrClosed))
			})

			DescribeTable(
				"Should write the last mark clean unless the log refused "+
					"an entry that holds a Seal",
				func(
					refused func(n int) *log.Entry,
					clean bool,
				) {
					open(logSize)
					n := logSize - reserve - log.FramesStart - 24
					Expect(l.Append(refused(n)).Wait()).Error().
						To(MatchError(ContainSubstring("log file is full")))
					closeLog()
					frames := walk(fileBytes(fs))
					last := frames[len(frames)-1]
					Expect(last.Count).To(BeZero())
					Expect(last.Clean).To(Equal(clean))
				},
				Entry("a Commit", commitEntry, true),
				Entry("a Seal", func(n int) *log.Entry {
					return fill(of(&log.Seal{Segment: 1, Length: 8}), n)
				}, false),
			)

			It("Should write the entries that come after the context of Run ends "+
				"until After closes, then a clean mark", func() {
				after = make(chan struct{})
				open(logSize)
				stop()
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(5)))
				Consistently(ran).ShouldNot(Receive())
				close(after)
				Eventually(ran).Should(Receive(BeNil()))
				frames := walk(fileBytes(fs))
				last := frames[len(frames)-1]
				Expect(last.Clean).To(BeTrue())
				Expect(last.Sequence).To(Equal(uint64(6)))
				Expect(hook.failures()).To(BeEmpty())
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().
					To(MatchError(log.ErrClosed))
			})

			It("Should give each of many concurrent entries one sequence, in linked "+
				"frames", func() {
				// Each of the 800 entries can take a frame of its own block.
				open(8 << 20)
				DeferCleanup(closeLog)
				var (
					wg   sync.WaitGroup
					mu   sync.Mutex
					seqs []uint64
				)
				for w := range 8 {
					wg.Go(func() {
						defer GinkgoRecover()
						for i := range 100 {
							seq := MustSucceed(
								l.Append(of(&log.Drop{Key: uint32(w*100 + i)})).Wait(),
							)
							mu.Lock()
							seqs = append(seqs, seq)
							mu.Unlock()
						}
					})
				}
				wg.Wait()
				Expect(seqs).To(HaveLen(800))
				Expect(seqs).To(ContainElements(uint64(5), uint64(804)))
				var entries uint32
				for _, f := range walk(fileBytes(fs)) {
					entries += f.Count
				}
				Expect(entries).To(Equal(uint32(800)))
			})
		})
	}
})
