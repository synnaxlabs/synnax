// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// syncTimeout bounds each wait on a sync of the disk, which a busy machine slows.
const syncTimeout = 10 * time.Second

// goExec runs each function on a new goroutine.
func goExec(f func()) { go f() }

// queue is an executor that runs each function at once until held, and then holds each
// until the test runs it.
type queue struct {
	mu    sync.Mutex
	held  bool
	funcs []func()
}

func (q *queue) exec(f func()) {
	q.mu.Lock()
	if !q.held {
		q.mu.Unlock()
		f()
		return
	}
	defer q.mu.Unlock()
	q.funcs = append(q.funcs, f)
}

func (q *queue) hold() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.held = true
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.funcs)
}

// take returns the held functions and holds no more of them.
func (q *queue) take() []func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	funcs := q.funcs
	q.funcs = nil
	return funcs
}

var _ = Describe("Budget", func() {
	DescribeTable(
		"Should refuse a budget with no limit, no width, or no executor",
		func(limit, width int, exec func(f func()), field string) {
			Expect(segment.NewBudget(limit, width, exec)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("no limit", 0, 32, goExec, "limit"),
		Entry("no width", 4, 0, goExec, "width"),
		Entry("no executor", 4, 32, nil, "executor"),
	)

	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var fs *opfs.FS
			BeforeEach(func() {
				fs = opfs.New(makeFS(), "open", "close", "sync", "syncdir")
			})

			// fresh returns n new handles of b with no write, so the first sync of each
			// syncs only its directory.
			fresh := func(b *segment.Budget, n int, prefix string) []*segment.Handle {
				GinkgoHelper()
				hs := make([]*segment.Handle, n)
				for i := range hs {
					name := fmt.Sprintf("%s%d.seg", prefix, i)
					hs[i] = MustSucceed(b.Create(fs, name))
				}
				DeferCleanup(func() {
					for _, h := range hs {
						Expect(h.Close()).To(Succeed())
					}
				})
				return hs
			}

			// dirty returns n handles of b with one write each since their last sync.
			dirty := func(b *segment.Budget, n int, prefix string) []*segment.Handle {
				GinkgoHelper()
				hs := fresh(b, n, prefix)
				for i, h := range hs {
					name := fmt.Sprintf("%s%d.seg", prefix, i)
					Expect(b.Sync(hs[i : i+1])).To(Succeed())
					Expect(h.WriteAt([]byte(name), 0)).To(Equal(len(name)))
				}
				return hs
			}

			It("Should keep held handles open outside its limit", func() {
				b := MustSucceed(segment.NewBudget(1, 1, goExec))
				held := make([]*segment.Handle, 3)
				for i := range held {
					name := fmt.Sprintf("w%d.seg", i)
					held[i] = MustSucceed(b.CreateHeld(fs, name))
					Expect(held[i].WriteAt([]byte(name), 0)).To(Equal(len(name)))
				}
				first := MustSucceed(b.Create(fs, "r0.seg"))
				second := MustSucceed(b.Create(fs, "r1.seg"))
				for _, h := range slices.Concat(held, []*segment.Handle{first, second}) {
					Expect(h.Close()).To(Succeed())
				}
				ops := fs.Ops()
				Expect(ops).To(ContainElement("close r0.seg"))
				Expect(slices.Index(ops, "close r0.seg")).
					To(BeNumerically("<", slices.Index(ops, "close w0.seg")))
				Expect(ops).ToNot(ContainElement(HavePrefix("sync w")))
				Expect(fs.MaxOpen()).To(Equal(4))
			})

			It(
				"Should keep held handles of existing files open outside its limit",
				func() {
					b := MustSucceed(segment.NewBudget(1, 1, goExec))
					held := make([]*segment.Handle, 3)
					for i := range held {
						name := fmt.Sprintf("w%d.seg", i)
						Expect(
							MustSucceed(b.CreateHeld(fs, name)).Close(),
						).To(Succeed())
					}
					for i := range held {
						held[i] = MustSucceed(b.OpenHeld(fs, fmt.Sprintf("w%d.seg", i)))
					}
					first := MustSucceed(b.Create(fs, "r0.seg"))
					for _, h := range slices.Concat(held, []*segment.Handle{first}) {
						Expect(h.Close()).To(Succeed())
					}
					Expect(fs.MaxOpen()).To(Equal(4))
				},
			)

			It("Should mark a held open of a missing file as corrupt", func() {
				b := MustSucceed(segment.NewBudget(1, 1, goExec))
				Expect(b.OpenHeld(fs, "missing.seg")).Error().To(SatisfyAll(
					beMarked(place.ErrCorrupt),
					MatchError(os.ErrNotExist),
					MatchError(ContainSubstring("segment file missing.seg is missing")),
				))
			})

			It("Should run at most its width of file and directory syncs at once "+
				"across callers", func() {
				b := MustSucceed(segment.NewBudget(16, 2, goExec))
				first, second := dirty(b, 3, "a"), fresh(b, 3, "b")
				release := fs.Hold()
				DeferCleanup(fs.Free)
				done := make(chan error, 2)
				go func() { done <- b.Sync(first) }()
				go func() { done <- b.Sync(second) }()
				Eventually(fs.Held()).WithTimeout(syncTimeout).Should(Receive())
				Eventually(fs.Held()).WithTimeout(syncTimeout).Should(Receive())
				Consistently(fs.Held()).ShouldNot(Receive())
				fs.Unhold()
				close(release)
				Eventually(done).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Eventually(done).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Expect(fs.MaxSyncs()).To(Equal(2))
				Expect(b.Sync(slices.Concat(first, second))).To(Succeed())
				Expect(fs.Ops()).To(HaveLen(3*3+3*2), "a synced handle syncs once")
			})

			It(
				"Should return each failed sync, in order, and still sync the rest",
				func() {
					b := MustSucceed(segment.NewBudget(16, 32, goExec))
					hs := dirty(b, 4, "")
					fs.FailSync("1.seg", errInjected)
					fs.FailSync("3.seg", errInjected)
					Expect(b.Sync(hs)).To(SatisfyAll(
						MatchError(errInjected),
						MatchError(MatchRegexp(`(?s)file 1\.seg.*file 3\.seg`)),
					))
					Expect(fs.Ops()).To(ContainElements("sync 0.seg", "sync 2.seg"))
					Expect(
						hs[1].WriteAt([]byte("x"), 0),
					).Error().
						To(MatchError(errInjected))
					Expect(hs[2].WriteAt([]byte("x"), 0)).To(Equal(1))
				},
			)

			It(
				"Should return the error of each sync at the index of its handle",
				func() {
					b := MustSucceed(segment.NewBudget(16, 32, goExec))
					hs := dirty(b, 3, "")
					fs.FailSync("1.seg", errInjected)
					errs := b.SyncEach(hs)
					Expect(errs).To(HaveLen(3))
					Expect(errs[0]).ToNot(HaveOccurred())
					Expect(errs[1]).To(SatisfyAll(
						MatchError(errInjected),
						MatchError(ContainSubstring("file 1.seg")),
					))
					Expect(errs[2]).ToNot(HaveOccurred())
				},
			)

			It(
				"Should run every sync on its executor and return after the last",
				func() {
					q := &queue{}
					b := MustSucceed(segment.NewBudget(16, 32, q.exec))
					hs := dirty(b, 3, "")
					q.hold()
					done := make(chan error, 1)
					go func() { done <- b.Sync(hs) }()
					Eventually(q.len).WithTimeout(syncTimeout).Should(Equal(3))
					funcs := q.take()
					for _, f := range slices.Backward(funcs[1:]) {
						f()
					}
					Consistently(done).ShouldNot(Receive())
					funcs[0]()
					Eventually(done).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Expect(fs.Ops()[6:]).To(Equal([]string{
						"sync 2.seg", "sync 1.seg", "sync 0.seg",
					}))
				},
			)

			It(
				"Should run the sync before a close in the call that closes, "+
					"inside its width",
				func() {
					var execs atomic.Int64
					b := MustSucceed(segment.NewBudget(2, 1, func(f func()) {
						execs.Add(1)
						go f()
					}))
					hs := dirty(b, 2, "")
					execs.Store(0)
					release := fs.Hold()
					synced := make(chan error, 1)
					go func() { synced <- b.Sync(hs[:1]) }()
					Eventually(fs.Held()).WithTimeout(syncTimeout).
						Should(Receive(Equal("0.seg")))
					created := make(chan *segment.Handle, 1)
					go func() {
						defer GinkgoRecover()
						created <- MustSucceed(b.Create(fs, "2.seg"))
					}()
					Consistently(fs.Held()).ShouldNot(Receive())
					fs.Unhold()
					close(release)
					Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					var third *segment.Handle
					Eventually(created).WithTimeout(syncTimeout).Should(Receive(&third))
					Expect(third.Close()).To(Succeed())
					Expect(
						execs.Load(),
					).To(Equal(int64(1)), "the close's sync is no job")
					Expect(fs.MaxSyncs()).To(Equal(1))
					ops := fs.Ops()
					Expect(slices.Index(ops, "sync 1.seg")).
						To(BeNumerically("<", slices.Index(ops, "close 1.seg")))
				},
			)

			It(
				"Should finish two closes in a row and the syncs that wait for them, "+
					"when the executor runs one job at a time",
				func() {
					jobs := make(chan func(), 16)
					go func() {
						for f := range jobs {
							f()
						}
					}()
					DeferCleanup(func() { close(jobs) })
					b := MustSucceed(
						segment.NewBudget(1, 1, func(f func()) { jobs <- f }),
					)
					first := dirty(b, 1, "a")[0]
					release := fs.Hold()
					created := make(chan *segment.Handle, 1)
					go func() {
						defer GinkgoRecover()
						created <- MustSucceed(b.Create(fs, "b0.seg"))
					}()
					Eventually(
						fs.Held(),
					).WithTimeout(syncTimeout).
						Should(Receive(Equal("a0.seg")))
					synced := make(chan error, 2)
					go func() { synced <- b.Sync([]*segment.Handle{first}) }()
					Consistently(synced).ShouldNot(Receive())
					fs.Unhold()
					close(release)
					var second *segment.Handle
					Eventually(
						created,
					).WithTimeout(syncTimeout).
						Should(Receive(&second))
					DeferCleanup(func() { Expect(second.Close()).To(Succeed()) })
					Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Expect(second.WriteAt([]byte("b0.seg"), 0)).To(Equal(6))
					third := MustSucceed(b.Create(fs, "c0.seg"))
					DeferCleanup(func() { Expect(third.Close()).To(Succeed()) })
					go func() { synced <- b.Sync([]*segment.Handle{second, first}) }()
					Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Expect(fs.Ops()).To(ContainElements("sync a0.seg", "sync b0.seg"))
				},
			)

			It(
				"Should sync a handle that waits for its close without a slot of "+
					"its own",
				func() {
					b := MustSucceed(segment.NewBudget(1, 1, goExec))
					hs := dirty(b, 1, "")
					release := fs.Hold()
					created := make(chan *segment.Handle, 1)
					go func() {
						defer GinkgoRecover()
						created <- MustSucceed(b.Create(fs, "1.seg"))
					}()
					Eventually(fs.Held()).WithTimeout(syncTimeout).
						Should(Receive(Equal("0.seg")))
					synced := make(chan error, 1)
					go func() { synced <- b.Sync(hs) }()
					Consistently(synced).ShouldNot(Receive())
					fs.Unhold()
					close(release)
					Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					var second *segment.Handle
					Eventually(
						created,
					).WithTimeout(syncTimeout).
						Should(Receive(&second))
					Expect(second.Close()).To(Succeed())
					opens := 0
					for _, op := range fs.Ops() {
						if op == "open 0.seg" {
							opens++
						}
					}
					Expect(opens).To(Equal(1), "a clean closed file opens for no sync")
				},
			)
		})
	}

	It("Should keep the limit and every byte with handles used from many goroutines",
		func() {
			for runKey := range uint64(32) {
				fs := opfs.New(xfs.NewMem(), "open", "close", "sync", "syncdir")
				b := MustSucceed(segment.NewBudget(3, 2, goExec))
				hs := make([]*segment.Handle, 8)
				for i := range hs {
					hs[i] = MustSucceed(b.Create(fs, fmt.Sprintf("%d.seg", i)))
				}
				var wg sync.WaitGroup
				errs := make([]error, len(hs))
				for i := range hs {
					wg.Go(func() {
						r := rand.New(rand.NewPCG(runKey, uint64(i)))
						for n := range 150 {
							o := hs[r.IntN(len(hs))]
							var err error
							switch r.IntN(4) {
							case 0:
								_, err = hs[i].WriteAt([]byte{byte(n)}, int64(n))
							case 1:
								_, err = o.ReadAt(make([]byte, 1), 0)
								if errors.Is(err, io.EOF) {
									err = nil
								}
							case 2:
								err = b.Sync([]*segment.Handle{o})
							default:
								err = b.Sync([]*segment.Handle{o, hs[i]})
							}
							if err != nil {
								errs[i] = err
								return
							}
							if r.IntN(4) == 0 {
								_, err = hs[i].WriteAt([]byte{byte(n)}, int64(n))
								if err != nil {
									errs[i] = err
									return
								}
							}
						}
					})
				}
				wg.Wait()
				Expect(errors.Join(errs...)).To(Succeed(), "run key %d", runKey)
				Expect(b.Sync(hs)).To(Succeed())
				for _, h := range hs {
					Expect(h.Close()).To(Succeed())
				}
				Expect(fs.MaxOpen()).To(BeNumerically("<=", 3), "run key %d", runKey)
			}
		},
	)
})
