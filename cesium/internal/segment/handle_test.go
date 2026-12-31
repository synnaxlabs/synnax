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
	"os"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var errInjected = errors.New("injected")

// beMarked matches an error that ref marks.
func beMarked(ref error) types.GomegaMatcher {
	return Satisfy(func(err error) bool { return errors.Is(err, ref) })
}

var _ = Describe("Handle", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var fs *opfs.FS
			BeforeEach(func() {
				inner := makeFS()
				MustSucceed(inner.Sub("12"))
				fs = opfs.New(inner, "open", "close", "sync", "syncdir")
			})

			var b *segment.Budget
			newBudget := func(limit int) *segment.Budget {
				GinkgoHelper()
				b = MustSucceed(segment.NewBudget(limit, 4, goExec))
				return b
			}

			syncOf := func(h *segment.Handle) error {
				return b.Sync([]*segment.Handle{h})
			}

			// write writes the name of h's file at offset 0 of it.
			write := func(h *segment.Handle, name string) {
				GinkgoHelper()
				Expect(h.WriteAt([]byte(name), 0)).To(Equal(len(name)))
			}

			// refuse expects a write of h to return failed, the error of its first
			// sync.
			refuse := func(h *segment.Handle, failed error) {
				GinkgoHelper()
				n, err := h.WriteAt([]byte("x"), 0)
				Expect(n).To(BeZero())
				Expect(err).To(BeIdenticalTo(failed))
			}

			read := func(h *segment.Handle, n int) string {
				GinkgoHelper()
				b := make([]byte, n)
				Expect(h.ReadAt(b, 0)).To(Equal(n))
				return string(b)
			}

			It(
				"Should keep at most its limit of files open, and reopen a closed one",
				func() {
					newBudget(2)
					handles := make([]*segment.Handle, 5)
					for i := range handles {
						name := fmt.Sprintf("%d.seg", i)
						handles[i] = MustSucceed(b.Create(fs, name))
						write(handles[i], name)
					}
					for i, h := range handles {
						Expect(read(h, 5)).To(Equal(fmt.Sprintf("%d.seg", i)))
					}
					for _, h := range handles {
						Expect(h.Close()).To(Succeed())
					}
					Expect(fs.MaxOpen()).To(Equal(2))
				},
			)

			It("Should close the idle handle that was used least recently", func() {
				newBudget(2)
				first := MustSucceed(b.Create(fs, "1.seg"))
				second := MustSucceed(b.Create(fs, "2.seg"))
				write(first, "1.seg")
				third := MustSucceed(b.Create(fs, "3.seg"))
				Expect(fs.Ops()).To(Equal([]string{
					"open 1.seg", "open 2.seg", "close 2.seg", "open 3.seg",
				}))
				for _, h := range []*segment.Handle{first, second, third} {
					Expect(h.Close()).To(Succeed())
				}
			})

			It("Should sync a handle with unsynced bytes before it closes it", func() {
				newBudget(1)
				first := MustSucceed(b.Create(fs, "1.seg"))
				write(first, "1.seg")
				second := MustSucceed(b.Create(fs, "2.seg"))
				Expect(fs.Ops()).To(Equal([]string{
					"open 1.seg", "sync 1.seg", "close 1.seg", "open 2.seg",
				}))
				Expect(read(first, 5)).To(Equal("1.seg"))
				Expect(second.Close()).To(Succeed())
				Expect(first.Close()).To(Succeed())
			})

			It("Should open a file in the place of a closed handle", func() {
				first := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				Expect(first.Close()).To(Succeed())
				created := make(chan *segment.Handle, 1)
				go func() {
					defer GinkgoRecover()
					created <- MustSucceed(b.Create(fs, "2.seg"))
				}()
				var second *segment.Handle
				Eventually(created).WithTimeout(syncTimeout).Should(Receive(&second))
				Expect(second.Close()).To(Succeed())
			})

			It("Should close a synced handle with no second sync", func() {
				newBudget(1)
				first := MustSucceed(b.Create(fs, "1.seg"))
				write(first, "1.seg")
				Expect(syncOf(first)).To(Succeed())
				second := MustSucceed(b.Create(fs, "2.seg"))
				Expect(fs.Ops()).To(Equal([]string{
					"open 1.seg", "sync 1.seg", "syncdir ", "close 1.seg", "open 2.seg",
				}))
				Expect(syncOf(first)).To(Succeed())
				Expect(fs.Ops()).To(HaveLen(5), "a clean handle opens for no sync")
				Expect(second.Close()).To(Succeed())
				Expect(first.Close()).To(Succeed())
			})

			It(
				"Should mark a handle failed when the sync before its close fails",
				func() {
					newBudget(1)
					first := MustSucceed(b.Create(fs, "1.seg"))
					write(first, "1.seg")
					fs.FailSync("1.seg", errInjected)
					second := MustSucceed(b.Create(fs, "2.seg"))
					fs.FailSync("1.seg", nil)
					Expect(
						first.WriteAt([]byte("x"), 0),
					).Error().
						To(MatchError(errInjected))
					Expect(syncOf(first)).To(MatchError(ContainSubstring(
						"segment file 1.seg failed, and it is never synced or " +
							"written again",
					)))
					Expect(read(first, 5)).To(Equal("1.seg"))
					Expect(fs.Ops()).ToNot(ContainElement("sync 1.seg"))
					Expect(second.Close()).To(Succeed())
					Expect(first.Close()).To(Succeed())
				},
			)

			It(
				"Should never sync or write a handle again after its own sync fails",
				func() {
					h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
					write(h, "1.seg")
					fs.FailSync("1.seg", errInjected)
					failed := syncOf(h)
					Expect(failed).To(SatisfyAll(
						MatchError(errInjected),
						MatchError(ContainSubstring("segment file 1.seg failed, and "+
							"it is never synced or written again")),
					))
					fs.FailSync("1.seg", nil)
					for range 3 {
						Expect(syncOf(h)).To(BeIdenticalTo(failed))
						refuse(h, failed)
					}
					Expect(fs.Ops()).To(Equal([]string{"open 1.seg"}))
					Expect(h.Close()).To(Succeed())
				},
			)

			It(
				"Should sync the directory of a created file at its first sync only",
				func() {
					newBudget(2)
					created := MustSucceed(b.Create(fs, "12/1.seg"))
					write(created, "12/1.s")
					Expect(syncOf(created)).To(Succeed())
					write(created, "12/1.s")
					Expect(syncOf(created)).To(Succeed())
					opened := b.Open(fs, "12/1.seg")
					Expect(read(opened, 6)).To(Equal("12/1.s"))
					Expect(opened.WriteAt([]byte("x"), 0)).To(Equal(1))
					Expect(syncOf(opened)).To(Succeed())
					Expect(fs.Ops()).To(Equal([]string{
						"open 12/1.seg",
						"sync 12/1.seg",
						"syncdir 12",
						"sync 12/1.seg",
						"open 12/1.seg",
						"sync 12/1.seg",
					}))
					Expect(created.Close()).To(Succeed())
					Expect(opened.Close()).To(Succeed())
				},
			)

			It(
				"Should mark a handle failed when the sync of its directory fails",
				func() {
					h := MustSucceed(newBudget(1).Create(fs, "12/1.seg"))
					fs.FailSyncDir(errInjected)
					err := syncOf(h)
					Expect(errors.Is(err, segment.ErrDirSync)).To(BeTrue())
					Expect(errors.Is(err, errInjected)).To(BeTrue())
					fs.FailSyncDir(nil)
					Expect(errors.Is(syncOf(h), segment.ErrDirSync)).To(BeTrue())
					Expect(h.Close()).To(Succeed())
				},
			)

			It("Should let a write pass a sync of the handle, and sync it at the next "+
				"sync", func() {
				h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				write(h, "1.seg")
				release := fs.Hold()
				synced := make(chan error, 1)
				go func() { synced <- syncOf(h) }()
				Eventually(
					fs.Held(),
				).WithTimeout(syncTimeout).
					Should(Receive(Equal("1.seg")))
				Expect(h.WriteAt([]byte("2.seg"), 0)).To(Equal(5))
				fs.Unhold()
				close(release)
				Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Expect(syncOf(h)).To(Succeed())
				Expect(fs.Ops()).To(Equal([]string{
					"open 1.seg", "sync 1.seg", "syncdir ", "sync 1.seg",
				}))
				Expect(read(h, 5)).To(Equal("2.seg"))
				Expect(h.Close()).To(Succeed())
			})

			It("Should keep the sync of a handle that the budget closed during a "+
				"directory sync of the handle, and sync the handle again", func() {
				h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				release := fs.Hold()
				synced := make(chan error, 1)
				go func() { synced <- syncOf(h) }()
				Eventually(
					fs.Held(),
				).WithTimeout(syncTimeout).
					Should(Receive(Equal("")))
				fs.Unhold()
				write(h, "1.seg")
				second := MustSucceed(b.Create(fs, "2.seg"))
				close(release)
				Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Expect(syncOf(h)).To(Succeed())
				Expect(fs.Ops()).To(Equal([]string{
					"open 1.seg", "sync 1.seg", "close 1.seg", "open 2.seg", "syncdir ",
				}))
				Expect(read(h, 5)).To(Equal("1.seg"))
				write(h, "2.seg")
				Expect(b.Sync([]*segment.Handle{h, second})).To(Succeed())
				Expect(second.Close()).To(Succeed())
				Expect(read(h, 5)).To(Equal("2.seg"))
				Expect(h.Close()).To(Succeed())
			})

			It("Should fail a sync that waits for a failed sync of the same handle",
				func() {
					h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
					write(h, "1.seg")
					fs.FailSync("1.seg", errInjected)
					release := fs.Hold()
					first := make(chan error, 1)
					go func() { first <- syncOf(h) }()
					Eventually(
						fs.Held(),
					).WithTimeout(syncTimeout).
						Should(Receive(Equal("1.seg")))
					second := make(chan error, 1)
					go func() { second <- syncOf(h) }()
					Expect(h.WriteAt([]byte("x"), 0)).To(Equal(1))
					Consistently(fs.Held()).ShouldNot(Receive())
					fs.FailSync("1.seg", nil)
					fs.Unhold()
					close(release)
					var failed error
					Eventually(first).WithTimeout(syncTimeout).Should(Receive(&failed))
					Expect(failed).To(MatchError(errInjected))
					Eventually(second).WithTimeout(syncTimeout).
						Should(Receive(BeIdenticalTo(failed)))
					refuse(h, failed)
					Expect(fs.Ops()).ToNot(ContainElement("sync 1.seg"))
					Expect(h.Close()).To(Succeed())
				},
			)

			// Only a race with the waiting syncs shows a mark that comes too late, so
			// the spec tries often, and the reads keep the lock of the budget busy.
			It("Should not sync a handle again when many syncs wait for a failed one",
				func() {
					busy := MustSucceed(newBudget(2).Create(fs, "busy.seg"))
					write(busy, "busy.seg")
					var stop atomic.Bool
					var reads, syncs sync.WaitGroup
					DeferCleanup(func() {
						stop.Store(true)
						reads.Wait()
						Expect(busy.Close()).To(Succeed())
					})
					for range 4 {
						reads.Go(func() {
							defer GinkgoRecover()
							for !stop.Load() {
								Expect(read(busy, 8)).To(Equal("busy.seg"))
							}
						})
					}
					for i := range 64 {
						name := fmt.Sprintf("%d.seg", i)
						h := MustSucceed(b.Create(fs, name))
						write(h, name)
						fs.FailSync(name, errInjected)
						release := fs.Hold()
						errs := make([]error, 4)
						for j := range errs {
							syncs.Go(func() { errs[j] = syncOf(h) })
						}
						Eventually(fs.Held()).WithTimeout(syncTimeout).
							Should(Receive(Equal(name)))
						fs.FailSync(name, nil)
						fs.Unhold()
						close(release)
						syncs.Wait()
						Expect(errs[0]).To(MatchError(errInjected))
						Expect(errs).To(HaveEach(BeIdenticalTo(errs[0])))
						Expect(fs.Ops()).ToNot(ContainElement("sync " + name))
						Expect(h.Close()).To(Succeed())
					}
				},
			)

			It("Should not sync a file again after the sync before its close failed",
				func() {
					newBudget(1)
					first := MustSucceed(b.Create(fs, "1.seg"))
					write(first, "1.seg")
					fs.FailSync("1.seg", errInjected)
					release := fs.Hold()
					created := make(chan *segment.Handle, 1)
					go func() {
						defer GinkgoRecover()
						created <- MustSucceed(b.Create(fs, "2.seg"))
					}()
					Eventually(
						fs.Held(),
					).WithTimeout(syncTimeout).
						Should(Receive(Equal("1.seg")))
					synced := make(chan error, 1)
					go func() { synced <- syncOf(first) }()
					read := make(chan error, 1)
					go func() {
						_, err := first.ReadAt(make([]byte, 5), 0)
						read <- err
					}()
					Consistently(synced).ShouldNot(Receive())
					Consistently(read).ShouldNot(Receive())
					fs.FailSync("1.seg", nil)
					fs.Unhold()
					close(release)
					Eventually(
						synced,
					).WithTimeout(syncTimeout).
						Should(Receive(MatchError(errInjected)))
					var second *segment.Handle
					Eventually(
						created,
					).WithTimeout(syncTimeout).
						Should(Receive(&second))
					Expect(second.Close()).To(Succeed())
					Eventually(read).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Expect(fs.Ops()).ToNot(ContainElement("sync 1.seg"))
					Expect(fs.Ops()).ToNot(ContainElement("syncdir "))
					Expect(first.Close()).To(Succeed())
				},
			)

			It("Should sync the directory of a created file once when two callers sync",
				func() {
					h := MustSucceed(newBudget(2).Create(fs, "12/1.seg"))
					release := fs.Hold()
					done := make(chan error, 2)
					go func() { done <- syncOf(h) }()
					Eventually(
						fs.Held(),
					).WithTimeout(syncTimeout).
						Should(Receive(Equal("12")))
					go func() { done <- syncOf(h) }()
					Consistently(fs.Held()).ShouldNot(Receive())
					fs.Unhold()
					close(release)
					Eventually(done).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Eventually(done).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					Expect(fs.Ops()).To(Equal([]string{"open 12/1.seg", "syncdir 12"}))
					Expect(h.Close()).To(Succeed())
				},
			)

			It("Should close a handle only once its calls in flight return", func() {
				h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				write(h, "1.seg")
				release := fs.Hold()
				synced := make(chan error, 1)
				go func() { synced <- syncOf(h) }()
				Eventually(
					fs.Held(),
				).WithTimeout(syncTimeout).
					Should(Receive(Equal("1.seg")))
				closed := make(chan error, 1)
				go func() { closed <- h.Close() }()
				Consistently(closed).ShouldNot(Receive())
				fs.Unhold()
				close(release)
				Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Eventually(closed).WithTimeout(syncTimeout).Should(Receive(BeNil()))
				Expect(fs.Ops()).To(ContainElement("close 1.seg"))
			})

			It(
				"Should wait for an idle handle when every open handle is in use",
				func() {
					newBudget(1)
					first := MustSucceed(b.Create(fs, "1.seg"))
					write(first, "1.seg")
					release := fs.Hold()
					synced := make(chan error, 1)
					go func() { synced <- syncOf(first) }()
					Eventually(
						fs.Held(),
					).WithTimeout(syncTimeout).
						Should(Receive(Equal("1.seg")))
					created := make(chan *segment.Handle, 1)
					go func() {
						defer GinkgoRecover()
						created <- MustSucceed(b.Create(fs, "2.seg"))
					}()
					Consistently(created).ShouldNot(Receive())
					fs.Unhold()
					close(release)
					Eventually(synced).WithTimeout(syncTimeout).Should(Receive(BeNil()))
					var second *segment.Handle
					Eventually(
						created,
					).WithTimeout(syncTimeout).
						Should(Receive(&second))
					Expect(fs.MaxOpen()).To(Equal(1))
					Expect(second.Close()).To(Succeed())
					Expect(first.Close()).To(Succeed())
				},
			)

			It(
				"Should open a held file past the limit when every open file is in use, "+
					"and close idle files to return under the limit",
				func() {
					newBudget(1)
					first := MustSucceed(b.Create(fs, "1.seg"))
					write(first, "1.seg")
					second := MustSucceed(b.Create(fs, "2.seg"))
					write(second, "2.seg")
					firstFile := MustSucceed(first.Hold())
					secondFile := MustSucceed(second.Hold())
					Expect(fs.MaxOpen()).To(Equal(2))
					p := make([]byte, 5)
					Expect(firstFile.ReadAt(p, 0)).To(Equal(5))
					Expect(string(p)).To(Equal("1.seg"))
					Expect(secondFile.ReadAt(p, 0)).To(Equal(5))
					Expect(string(p)).To(Equal("2.seg"))
					first.Release()
					second.Release()
					third := MustSucceed(b.Create(fs, "3.seg"))
					ops := fs.Ops()
					Expect(ops[len(ops)-3:]).To(Equal(
						[]string{"close 1.seg", "close 2.seg", "open 3.seg"},
					))
					for _, h := range []*segment.Handle{first, second, third} {
						Expect(h.Close()).To(Succeed())
					}
				},
			)

			It("Should close a held handle only after its Release", func() {
				h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				MustSucceed(h.Hold())
				closed := make(chan error, 1)
				go func() { closed <- h.Close() }()
				Consistently(closed).ShouldNot(Receive())
				h.Release()
				Eventually(closed).WithTimeout(syncTimeout).Should(Receive(BeNil()))
			})

			It("Should refuse every call after Close", func() {
				h := MustSucceed(newBudget(1).Create(fs, "1.seg"))
				Expect(h.Close()).To(Succeed())
				closed := "segment file 1.seg: segment handle is closed"
				Expect(syncOf(h)).To(MatchError(closed))
				Expect(h.Hold()).Error().To(MatchError(closed))
				Expect(h.ReadAt(make([]byte, 1), 0)).Error().To(MatchError(closed))
				Expect(h.WriteAt([]byte("x"), 0)).Error().To(MatchError(closed))
				Expect(h.Close()).To(Succeed())
			})

			It("Should refuse a handle of a file that is missing as corrupt, and keep "+
				"the error of the file system", func() {
				h := newBudget(1).Open(fs, "1.seg")
				missing := SatisfyAll(
					beMarked(place.ErrCorrupt),
					MatchError(os.ErrNotExist),
					MatchError(ContainSubstring("segment file 1.seg is missing")),
				)
				Expect(h.Hold()).Error().To(missing)
				Expect(h.ReadAt(make([]byte, 1), 0)).Error().To(missing)
				Expect(h.Close()).To(Succeed())
			})

			It("Should return the error of the file system for a create in a missing "+
				"directory", func() {
				Expect(newBudget(1).Create(fs, "13/1.seg")).Error().To(SatisfyAll(
					MatchError(os.ErrNotExist),
					Not(beMarked(place.ErrCorrupt)),
				))
			})
		})
	}
})
