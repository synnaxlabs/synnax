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
	"os"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const logSize = 8 << 20

// fileTimeout bounds a wait for synced file work, which can pass 1 s on a busy box.
const fileTimeout = 10 * time.Second

// fillers is how many entries of 10,000 intents pass three quarters of a log.
const fillers = 48

func goExec(f func()) {
	go func() {
		defer GinkgoRecover()
		f()
	}()
}

// prepared records what an owner reports to its Prepared hook.
type prepared struct {
	mu   sync.Mutex
	next []uint64
	errs []error
}

func (p *prepared) on(next uint64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next = append(p.next, next)
	p.errs = append(p.errs, err)
}

func (p *prepared) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.next)
}

// start runs c until the spec ends.
func start(c *checkpoint.Owner) {
	GinkgoHelper()
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- c.Run(ctx) }()
	DeferCleanup(func() {
		Expect(c.Close()).To(Succeed())
		Eventually(ran).Should(Receive(BeNil()))
		cancel()
	})
}

var _ = Describe("Owner", func() {
	DescribeTable(
		"Should refuse a config with a field that is not set",
		func(change func(*checkpoint.Config), field string) {
			cfg := checkpoint.Config{
				FS:       xfs.NewMem(),
				LogSize:  logSize,
				Prepared: func(uint64, error) {},
				Executor: goExec,
			}
			change(&cfg)
			Expect(checkpoint.New(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("file system", func(c *checkpoint.Config) { c.FS = nil }, "fs"),
		Entry("log size", func(c *checkpoint.Config) { c.LogSize = 0 }, "log_size"),
		Entry("prepared", func(c *checkpoint.Config) { c.Prepared = nil }, "prepared"),
		Entry("executor", func(c *checkpoint.Config) { c.Executor = nil }, "executor"),
	)

	It("Should return the error of ctx from Run when ctx is done", func() {
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:       xfs.NewMem(),
			LogSize:  logSize,
			Prepared: func(uint64, error) {},
			Executor: goExec,
		}))
		ctx, cancel := context.WithCancel(context.Background())
		ran := make(chan error, 1)
		go func() { ran <- c.Run(ctx) }()
		cancel()
		Eventually(ran).Should(Receive(MatchError(context.Canceled)))
	})

	Describe("Close", func() {
		// closeAfter queues a head of each of gs on a running owner, then returns the
		// error of Close. A leftover file fails the head of generation 2.
		closeAfter := func(gs ...uint64) error {
			GinkgoHelper()
			fs := xfs.NewMem()
			leftover := MustSucceed(
				fs.Open(checkpoint.Name(2), os.O_CREATE|os.O_RDWR),
			)
			Expect(leftover.Close()).To(Succeed())
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:       fs,
				DB:       db,
				LogSize:  logSize,
				Prepared: func(uint64, error) {},
				Executor: goExec,
			}))
			ran := make(chan error, 1)
			go func() { ran <- c.Run(context.Background()) }()
			for _, g := range gs {
				c.Head(g, sample(2))
			}
			err := c.Close()
			Eventually(ran).Should(Receive(BeNil()))
			return err
		}

		It("Should return the error of the last head", func() {
			Expect(closeAfter(2)).To(MatchError(ContainSubstring("exists")))
		})

		It("Should return nil after a later head succeeds", func() {
			Expect(closeAfter(2, 3)).To(Succeed())
		})
	})

	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				fs xfs.FS
				p  *prepared
				c  *checkpoint.Owner
			)
			BeforeEach(func() {
				fs, p = makeFS(), &prepared{}
				c = MustSucceed(checkpoint.New(checkpoint.Config{
					FS:       fs,
					DB:       db,
					LogSize:  logSize,
					Prepared: p.on,
					Executor: goExec,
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
				Expect(p.next).To(Equal([]uint64{4}))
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
					empty := checkpoint.Encode(db, 1, &state.Snapshot{Sequence: 1})
					Expect(checkpoint.Write(fs, 1, empty)).To(Succeed())
					c.Head(2, sample(2))
					Eventually(func() error {
						_, _, err := checkpoint.Read(fs, 2)
						return err
					}).WithTimeout(fileTimeout).Should(Succeed())
					_, s := MustSucceed2(checkpoint.Read(fs, 2))
					Expect(s.Sequence).To(Equal(sample(2).Sequence))
					Expect(exists(checkpoint.Name(1))).To(BeTrue())
					c.Head(3, sample(2))
					// Clean removes the head before the log, so wait for both.
					Eventually(func() bool {
						return exists(checkpoint.Name(1)) || exists(log.Name(1))
					}).WithTimeout(fileTimeout).Should(BeFalse())
					Expect(exists(checkpoint.Name(2))).To(BeTrue())
				},
			)

			It("Should leave the older head and its logs when a head fails, until a "+
				"later head", func() {
				for _, g := range []uint64{1, 2, 3} {
					Expect(log.Prepare(fs, g, logSize)).To(Succeed())
				}
				empty := checkpoint.Encode(db, 1, &state.Snapshot{Sequence: 1})
				Expect(checkpoint.Write(fs, 1, empty)).To(Succeed())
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
			})

			It("Should remove a whole log file whose sync fails, and make it again at "+
				"the next ask", func() {
				Expect(log.Prepare(fs, 4, logSize)).To(Succeed())
				faults := newOpFS(fs)
				faults.failSync = 1
				q := &prepared{}
				fc := MustSucceed(checkpoint.New(checkpoint.Config{
					FS:       faults,
					DB:       db,
					LogSize:  logSize,
					Prepared: q.on,
					Executor: goExec,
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
				Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
				Expect(checkpoint.Write(fs, 1, checkpoint.Encode(db, 1, &state.Snapshot{
					Limits: state.Limits{Segments: 1, Alignments: 1},
				}))).To(Succeed())
				var (
					l     *log.Log
					cp    *checkpoint.Owner
					ready = make(chan uint64, 4)
				)
				st := MustSucceed(state.Open(state.Config{
					Versions: set.New[uint16](1),
					Version:  1,
					Append:   func(e *log.Entry) { l.Append(e) },
					Executor: goExec,
					OnHead:   func(g uint64, s *state.Snapshot) { cp.Head(g, s) },
				}, &state.Snapshot{Limits: state.Limits{Segments: 1, Alignments: 1}}))
				cp = MustSucceed(checkpoint.New(checkpoint.Config{
					FS:      fs,
					DB:      db,
					LogSize: logSize,
					Prepared: func(next uint64, err error) {
						l.Prepared(next, err)
						ready <- next
					},
					Executor: goExec,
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
					Prepare: cp.Prepare,
					OnSwitched: func(g uint64) {
						Expect(st.Switch(g)).To(Succeed())
					},
					DB:         db,
					Generation: 1,
					Sequence:   1,
				}))
				ctx, cancel := context.WithCancel(context.Background())
				DeferCleanup(cancel)
				var wg sync.WaitGroup
				runs := []func(context.Context) error{st.Run, l.Run, cp.Run}
				for _, run := range runs {
					wg.Go(func() {
						defer GinkgoRecover()
						Expect(run(ctx)).To(Succeed())
					})
				}
				DeferCleanup(func() {
					Expect(l.Close()).To(Succeed())
					Expect(cp.Close()).To(Succeed())
					Expect(st.Close()).To(Succeed())
					wg.Wait()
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
				Expect(w.Commit(c)).To(Succeed())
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
					for k := range uint32(10_000) {
						filler.Add(&log.Intent{Key: 1_000_000 + i*10_000 + k})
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
				Expect(len(head.Intents) % 10_000).To(BeZero())
				Expect(len(head.Intents)).To(BeNumerically("<", fillers*10_000))
				Expect(MustSucceed(st.Snapshot()).Intents).To(HaveLen(fillers * 10_000))
				Eventually(
					func() bool { return slices.Collect(st.Channel(5).All())[0].Sealed },
				).
					WithTimeout(fileTimeout).
					Should(BeTrue())
			},
		)
	}
})
