// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	// reserve is the delete reserve of each log under test, smaller than the default
	// so that a log fills in fewer and smaller entries.
	reserve = 64 << 10
	logSize = 8 * reserve
)

// fileTimeout bounds a wait for synced file work, which can pass 1 s on a busy box.
const fileTimeout = 10 * time.Second

const (
	// intents is the count of intents in a filler entry, of 16 bytes each.
	intents = 625
	// fillers is how many filler entries pass three quarters of a log.
	fillers = 48
)

func goExec(f func()) {
	go func() {
		defer GinkgoRecover()
		f()
	}()
}

// startGroup prepares log 1 of logSize and head 1 of snap on fs, opens a state with
// bounds, a checkpoint owner, and the log, and runs them as runGroup does. ready
// receives
// each generation that the owner prepares.
func startGroup(
	fs xfs.FS,
	logSize int64,
	bounds state.Bounds,
	snap state.Snapshot,
) (st *state.State, l *log.Log, ready chan uint64) {
	GinkgoHelper()
	head, opened := snap, snap
	Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
	Expect(checkpoint.Write(fs, db, 1, &head)).To(Succeed())
	var cp *checkpoint.Owner
	ready = make(chan uint64, 8)
	logDone := make(chan struct{})
	st = MustSucceed(state.Open(state.Config{
		Versions: set.New[uint16](1),
		Version:  testutil.Version(1),
		Append:   func(e *log.Entry) { l.Append(e) },
		Executor: goExec,
		OnHead:   func(g uint64, s *state.Snapshot) { cp.Head(g, s) },
		Bounds:   bounds,
		Now:      func() telem.TimeStamp { return 0 },
		After:    logDone,
	}, &opened))
	cp = MustSucceed(checkpoint.New(checkpoint.Config{
		FS:      fs,
		DB:      db,
		LogSize: logSize,
		OnPrepared: func(next uint64, err error) {
			l.Prepared(next, err)
			ready <- next
		},
		OnFailed: noFailure,
		Executor: goExec,
		After:    logDone,
	}))
	l = MustSucceed(log.Start(log.Config{
		FS:       fs,
		Executor: goExec,
		OnDurable: func(seq uint64, records []log.Record) {
			Expect(st.Durable(seq, records)).To(Succeed())
		},
		OnRefused: func(records []log.Record, err error) {
			Expect(st.Refused(records, err)).To(Succeed())
		},
		Prepare:       cp.Prepare,
		OnSwitched:    func(g uint64) { Expect(st.Switch(g)).To(Succeed()) },
		DB:            db,
		Generation:    1,
		Sequence:      1,
		DeleteReserve: reserve,
	}))
	runGroup(st, l, cp, logDone)
	return st, l, ready
}

// calls records the calls of an owner hook that gets a generation and an error.
type calls struct {
	mu          sync.Mutex
	generations []uint64
	errs        []error
}

func (c *calls) on(generation uint64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generations = append(c.generations, generation)
	c.errs = append(c.errs, err)
}

func (c *calls) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.generations)
}

// beMarked matches an error that ref marks.
func beMarked(ref error) types.GomegaMatcher {
	return Satisfy(func(err error) bool { return errors.Is(err, ref) })
}

// noFailure fails the spec for a head that fails.
func noFailure(generation uint64, err error) {
	GinkgoHelper()
	Expect(err).ToNot(HaveOccurred(), "head %d", generation)
}

// runGroup runs st, l, and cp until the spec ends. At the end, l stops first, then st
// and cp, whose After is logDone, which closes once l stops.
func runGroup(
	st *state.State,
	l *log.Log,
	cp *checkpoint.Owner,
	logDone chan struct{},
) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		defer GinkgoRecover()
		Expect(st.Run(ctx)).To(Succeed())
	})
	wg.Go(func() {
		defer GinkgoRecover()
		defer close(logDone)
		Expect(l.Run(ctx)).To(Succeed())
	})
	wg.Go(func() { cp.Run(ctx) })
	DeferCleanup(func() {
		cancel()
		wg.Wait()
	})
}

// start runs c until the spec ends, and returns a function that stops it first.
func start(c *checkpoint.Owner) (stop func()) {
	GinkgoHelper()
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		c.Run(ctx)
		close(ran)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		Eventually(ran).Should(BeClosed())
	})
	DeferCleanup(stop)
	return stop
}

var _ = Describe("Owner", func() {
	DescribeTable(
		"Should refuse a config with a field that is not set",
		func(change func(*checkpoint.Config), field string) {
			cfg := checkpoint.Config{
				FS:         xfs.NewMem(),
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   func(uint64, error) {},
				Executor:   goExec,
			}
			change(&cfg)
			Expect(checkpoint.New(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("file system", func(c *checkpoint.Config) { c.FS = nil }, "fs"),
		Entry("log size", func(c *checkpoint.Config) { c.LogSize = 0 }, "log_size"),
		Entry(
			"on prepared",
			func(c *checkpoint.Config) { c.OnPrepared = nil },
			"on_prepared",
		),
		Entry(
			"on failed",
			func(c *checkpoint.Config) { c.OnFailed = nil },
			"on_failed",
		),
		Entry(
			"a negative cache size",
			func(c *checkpoint.Config) { c.CacheSize = -1 },
			"cache_size",
		),
	)

	DescribeTable("Should run the queued work when ctx ends before Run takes it", func(
		exec func(func()),
	) {
		fs := xfs.NewMem()
		prepared, failed := &calls{}, &calls{}
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			LogSize:    logSize,
			OnPrepared: prepared.on,
			OnFailed:   failed.on,
			Executor:   exec,
		}))
		c.Prepare(4)
		c.Head(3, sample(2))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Run(ctx)
		Expect(prepared.generations).To(Equal([]uint64{4}))
		Expect(prepared.errs).To(HaveExactElements(BeNil()))
		Expect(failed.generations).To(BeEmpty())
		Expect(readErr(fs, 3)).To(Succeed())
		Expect(fs.Exists(log.Name(4))).To(BeTrue())
	},
		Entry("on the executor", goExec),
		Entry("on the goroutine of Run without an executor", nil),
	)

	It("Should run the work that comes after ctx ends until After closes", func() {
		fs := xfs.NewMem()
		prepared := &calls{}
		after := make(chan struct{})
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			LogSize:    logSize,
			OnPrepared: prepared.on,
			OnFailed:   noFailure,
			Executor:   goExec,
			After:      after,
		}))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		ran := make(chan struct{})
		go func() {
			c.Run(ctx)
			close(ran)
		}()
		c.Prepare(4)
		Eventually(prepared.count).Should(Equal(1))
		Consistently(ran).ShouldNot(BeClosed())
		c.Prepare(5)
		close(after)
		Eventually(ran).Should(BeClosed())
		Expect(prepared.generations).To(Equal([]uint64{4, 5}))
		Expect(prepared.errs).To(HaveExactElements(BeNil(), BeNil()))
	})

	DescribeTable("Should keep the older heads and logs only with the clean disabled",
		func(disabled bool) {
			fs := xfs.NewMem()
			for _, g := range []uint64{1, 2, 3} {
				Expect(log.Prepare(fs, g, logSize)).To(Succeed())
			}
			Expect(
				checkpoint.Write(fs, db, 1, &state.Snapshot{Sequence: 1}),
			).To(Succeed())
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:            fs,
				DB:            db,
				LogSize:       logSize,
				OnPrepared:    func(uint64, error) {},
				OnFailed:      noFailure,
				Executor:      goExec,
				CleanDisabled: disabled,
			}))
			stop := start(c)
			c.Head(2, sample(2))
			c.Head(3, sample(2))
			Eventually(func() error {
				return readErr(fs, 3)
			}).WithTimeout(fileTimeout).Should(Succeed())
			// Run ends only after the write of the head and its clean.
			stop()
			for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
				Expect(fs.Exists(name)).To(Equal(disabled), name)
			}
		},
		Entry("when the clean is disabled", true),
		Entry("when the clean runs", false),
	)

	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				fs     xfs.FS
				p      *calls
				failed *calls
				c      *checkpoint.Owner
			)
			BeforeEach(func() {
				fs, p, failed = makeFS(), &calls{}, &calls{}
				c = MustSucceed(checkpoint.New(checkpoint.Config{
					FS:         fs,
					DB:         db,
					LogSize:    logSize,
					OnPrepared: p.on,
					OnFailed:   failed.on,
					Executor:   goExec,
				}))
				start(c)
			})

			exists := func(name string) bool {
				GinkgoHelper()
				return MustSucceed(fs.Exists(name))
			}

			It("Should make the file of the next log and report it", func() {
				f := MustSucceed(fs.Open(checkpoint.Name(4), os.O_CREATE|os.O_RDWR))
				Expect(f.Close()).To(Succeed())
				c.Prepare(4)
				Eventually(p.count).WithTimeout(fileTimeout).Should(Equal(1))
				Expect(p.generations).To(Equal([]uint64{4}))
				Expect(p.errs).To(Equal([]error{nil}))
				Expect(
					MustSucceed(fs.Stat(log.Name(4))).Size(),
				).To(Equal(int64(logSize)))
				Expect(exists(checkpoint.Name(4))).To(BeFalse())
			})

			It(
				"Should write the head of a switched log and keep the older head",
				func() {
					for _, g := range []uint64{1, 2, 3} {
						Expect(log.Prepare(fs, g, logSize)).To(Succeed())
					}
					Expect(
						checkpoint.Write(fs, db, 1, &state.Snapshot{Sequence: 1}),
					).To(Succeed())
					c.Head(2, sample(2))
					Eventually(func() error {
						_, _, err := checkpoint.Read(fs, 2)
						return err
					}).WithTimeout(fileTimeout).Should(Succeed())
					_, s := MustSucceed2(checkpoint.Read(fs, 2))
					Expect(s.Sequence).To(Equal(sample(2).Sequence))
					Expect(exists(checkpoint.Name(1))).To(BeTrue())
					c.Head(3, sample(2))
					// The clean removes the head before the log, so wait for both.
					Eventually(func() bool {
						return exists(checkpoint.Name(1)) || exists(log.Name(1))
					}).WithTimeout(fileTimeout).Should(BeFalse())
					Expect(exists(checkpoint.Name(2))).To(BeTrue())
				},
			)

			It("Should report a failed head, and leave the older head and its logs "+
				"until a later head", func() {
				for _, g := range []uint64{1, 2, 3} {
					Expect(log.Prepare(fs, g, logSize)).To(Succeed())
				}
				Expect(
					checkpoint.Write(fs, db, 1, &state.Snapshot{Sequence: 1}),
				).To(Succeed())
				leftover := MustSucceed(
					fs.Open(checkpoint.Name(2), os.O_CREATE|os.O_RDWR),
				)
				Expect(leftover.Close()).To(Succeed())
				c.Head(2, sample(2))
				c.Head(3, sample(2))
				Eventually(func() error {
					_, _, err := checkpoint.Read(fs, 3)
					return err
				}).WithTimeout(fileTimeout).Should(Succeed())
				Expect(checkpoint.Read(fs, 2)).Error().
					To(MatchError(checkpoint.ErrIncomplete))
				Expect(exists(checkpoint.Name(1))).To(BeTrue(), "the newest older head")
				Expect(exists(log.Name(1))).To(BeTrue())
				Expect(failed.generations).To(Equal([]uint64{2}))
				Expect(failed.errs[0]).To(SatisfyAll(
					MatchError(ContainSubstring("failed to write the head of log 2")),
					MatchError(ContainSubstring("exists")),
				))
			})

			It("Should report a failed clean and keep the head that it wrote", func() {
				for _, g := range []uint64{1, 2} {
					Expect(log.Prepare(fs, g, logSize)).To(Succeed())
				}
				Expect(
					checkpoint.Write(fs, db, 1, &state.Snapshot{Sequence: 1}),
				).To(Succeed())
				faults := newOpFS(fs)
				faults.failRead = checkpoint.Name(1)
				f := &calls{}
				fc := MustSucceed(checkpoint.New(checkpoint.Config{
					FS:         faults,
					DB:         db,
					LogSize:    logSize,
					OnPrepared: func(uint64, error) {},
					OnFailed:   f.on,
					Executor:   goExec,
				}))
				start(fc)
				fc.Head(2, sample(2))
				Eventually(f.count).WithTimeout(fileTimeout).Should(Equal(1))
				Expect(f.generations).To(Equal([]uint64{2}))
				Expect(f.errs[0]).To(SatisfyAll(
					beMarked(checkpoint.ErrCleanFailed),
					MatchError(errRead),
					MatchError(ContainSubstring(
						"remove the heads, logs, and parts that log 2 no longer needs",
					)),
				))
				_, s := MustSucceed2(checkpoint.Read(fs, 2))
				Expect(s.Sequence).To(Equal(sample(2).Sequence))
				Expect(exists(checkpoint.Name(1))).To(BeTrue())
				Expect(exists(log.Name(1))).To(BeTrue())
			})

			It("Should remove a whole log file whose sync fails, and make it again at "+
				"the next ask", func() {
				Expect(log.Prepare(fs, 4, logSize)).To(Succeed())
				faults := newOpFS(fs)
				faults.failSync = 1
				q := &calls{}
				fc := MustSucceed(checkpoint.New(checkpoint.Config{
					FS:         faults,
					DB:         db,
					LogSize:    logSize,
					OnPrepared: q.on,
					OnFailed:   noFailure,
					Executor:   goExec,
				}))
				start(fc)
				fc.Prepare(4)
				Eventually(q.count).WithTimeout(fileTimeout).Should(Equal(1))
				Expect(q.errs[0]).To(MatchError(errSync))
				Expect(exists(log.Name(4))).To(BeFalse())
				fc.Prepare(4)
				Eventually(q.count).WithTimeout(fileTimeout).Should(Equal(2))
				Expect(q.errs[1]).ToNot(HaveOccurred())
				Expect(
					MustSucceed(fs.Stat(log.Name(4))).Size(),
				).To(Equal(int64(logSize)))
			})

			It(
				"Should refuse the file of a next log when the root holds 16 logs",
				func() {
					for g := range uint64(16) {
						f := MustSucceed(fs.Open(log.Name(g+1), os.O_CREATE|os.O_RDWR))
						Expect(f.Close()).To(Succeed())
					}
					c.Prepare(17)
					Eventually(p.count).WithTimeout(fileTimeout).Should(Equal(1))
					Expect(p.errs[0]).To(SatisfyAll(
						MatchError(checkpoint.ErrDiskFull),
						MatchError("16 logs since the oldest head: disk full"),
					))
					Expect(exists(log.Name(17))).To(BeFalse())
					Expect(fs.Remove(log.Name(1))).To(Succeed())
					c.Prepare(17)
					Eventually(p.count).WithTimeout(fileTimeout).Should(Equal(2))
					Expect(p.errs[1]).ToNot(HaveOccurred())
				},
			)
		})
	}

	for fsName, makeFS := range fstestutil.FileSystems {
		It(
			"Should switch a log of a running state and write a head of its durable "+
				"state, on "+fsName,
			func() {
				fs := makeFS()
				st, l, ready := startGroup(fs, logSize, state.Bounds{}, state.Snapshot{
					Limits: state.Limits{Segments: 1, Alignments: 1},
				})

				w := MustSucceed(st.OpenWriter(context.Background(), state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 5, DataType: 4}},
					Clock: 5,
					Start: 10,
				}))
				id := MustSucceed(w.NewSegment(5))
				n := MustSucceed(w.NewAlignment())
				c := &log.Commit{
					Samples: 2, Alignment: uint64(n) << 32, First: 10, Last: 20,
					Slots: []log.Slot{{Segment: id, Length: 16, TailCRC: 7}},
				}
				Expect(w.Commit(nil, c)).Error().To(Succeed())
				var e log.Entry
				e.Add(
					&log.Create{Segment: id, Key: 5, Clock: 5, Version: 1, DataType: 4},
				)
				e.Add(c)
				MustSucceed(l.Append(&e).Wait())
				Expect(w.Close()).To(Succeed())
				Eventually(ready).
					WithTimeout(fileTimeout).
					Should(Receive(Equal(uint64(2))))
				for i := range uint32(fillers) {
					var filler log.Entry
					for k := range uint32(intents) {
						filler.Add(&log.Intent{Key: 1_000_000 + i*intents + k})
					}
					MustSucceed(l.Append(&filler).Wait())
				}
				Eventually(func() error {
					_, _, err := checkpoint.Read(fs, 2)
					return err
				}).WithTimeout(fileTimeout).Should(Succeed())
				_, head := MustSucceed2(checkpoint.Read(fs, 2))
				next := MustSucceed(
					log.DecodeHeader(fileBytes(fs, log.Name(2)), db, 2, 0),
				)
				Expect(head.Sequence).To(Equal(next.Sequence - 1))
				Expect(slices.Collect(head.Channels[0].All())[0].Sealed).
					To(BeFalse(), "sealed after the switch")
				Expect(len(head.Intents) % intents).To(BeZero())
				Expect(len(head.Intents)).To(BeNumerically("<", fillers*intents))
				Expect(
					MustSucceed(st.Snapshot()).Intents,
				).To(HaveLen(fillers * intents))
				Expect(slices.Collect(st.Channel(5).All())[0].Sealed).
					To(BeFalse(), "a switch keeps an unheld segment below its bounds open")
			},
		)
	}
})

var _ = Describe("Switch timer", func() {
	timed := func(clock *timetestutil.Clock, asks *atomic.Int32) checkpoint.Config {
		return checkpoint.Config{
			FS:             xfs.NewMem(),
			DB:             db,
			LogSize:        logSize,
			OnPrepared:     func(uint64, error) {},
			OnFailed:       noFailure,
			Executor:       goExec,
			Clock:          clock,
			SwitchInterval: 24 * time.Hour,
			Switch:         func() { asks.Add(1) },
		}
	}

	DescribeTable(
		"Should refuse a switch interval with a field that it needs not set",
		func(change func(*checkpoint.Config), field string) {
			cfg := timed(timetestutil.NewClock(time.Unix(0, 0)), &atomic.Int32{})
			change(&cfg)
			Expect(checkpoint.New(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("clock", func(c *checkpoint.Config) { c.Clock = nil }, "clock"),
		Entry("switch", func(c *checkpoint.Config) { c.Switch = nil }, "switch"),
		Entry(
			"a negative interval",
			func(c *checkpoint.Config) { c.SwitchInterval = -time.Hour },
			"switch_interval",
		),
	)

	It("Should ask for a switch once the last head is the switch interval old", func() {
		clock := timetestutil.NewClock(time.Unix(0, 0))
		var asks atomic.Int32
		c := MustSucceed(checkpoint.New(timed(clock, &asks)))
		start(c)
		Eventually(clock.Pending).Should(Equal(1))
		clock.Advance(23 * time.Hour)
		c.Head(2, sample(2))
		clock.Advance(time.Hour)
		Consistently(asks.Load).Should(BeZero())
		clock.Advance(23 * time.Hour)
		Eventually(asks.Load).Should(Equal(int32(1)))
	})

	It("Should stop the switch timer once Run returns", func() {
		clock := timetestutil.NewClock(time.Unix(0, 0))
		var asks atomic.Int32
		c := MustSucceed(checkpoint.New(timed(clock, &asks)))
		stop := start(c)
		Eventually(clock.Pending).Should(Equal(1))
		stop()
		// A state that still runs can hand over a head.
		c.Head(2, sample(2))
		Expect(clock.Pending()).To(BeZero())
		clock.Advance(24 * time.Hour)
		Consistently(asks.Load).Should(BeZero())
	})
})

var _ = Describe("Clean at open", func() {
	It(
		"Should remove a part that no head names once Run starts, with no switch",
		func() {
			fs := xfs.NewMem()
			stray := fmt.Sprintf("%016x.part", 99)
			f := MustSucceed(fs.Open(stray, os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   noFailure,
				Executor:   goExec,
				Live:       1,
			}))
			start(c)
			Eventually(
				func() (bool, error) { return fs.Exists(stray) },
			).Should(BeFalse())
		},
	)
})
