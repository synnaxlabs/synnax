// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// hookedFS runs write on each write of the index file, in place or through the
// temporary file that replaces it, counts the replaces, and fails the next failOpens
// opens of the index file.
type hookedFS struct {
	xfs.FS
	write     func(p []byte) error
	replaces  atomic.Int32
	failOpens atomic.Int32
}

func (fs *hookedFS) Open(name string, flag int) (xfs.File, error) {
	if name == "index.domain" && fs.failOpens.Add(-1) >= 0 {
		return nil, ErrFault
	}
	f, err := fs.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if name == "index.domain.tmp" {
		fs.replaces.Add(1)
	} else if name != "index.domain" {
		return f, nil
	}
	return &hookedFile{File: f, fs: fs}, nil
}

type hookedFile struct {
	xfs.File
	fs *hookedFS
}

func (f *hookedFile) hook(p []byte) error {
	if f.fs.write != nil {
		return f.fs.write(p)
	}
	return nil
}

func (f *hookedFile) Write(p []byte) (int, error) {
	if err := f.hook(p); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func (f *hookedFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.hook(p); err != nil {
		return 0, err
	}
	return f.File.WriteAt(p, off)
}

var _ = Describe("Index Persist", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db *domain.DB
				fs xfs.FS
			)
			BeforeEach(func() {
				fs = openFS()
				db = MustOpen(domain.Open(domain.Config{
					FS:              fs,
					FileSize:        5 * telem.Byte,
					GCThreshold:     0,
					Instrumentation: PanicLogger(),
				}))
			})

			Describe("Concurrent writers", func() {
				// The race is in the index, not the FS. On the OS FS, a sync on each
				// write slows the writers, so the check runs on the memory FS.
				if fsName == "memFS" {
					It("Should persist every domain", func(ctx SpecContext) {
						const (
							workers = 8
							commits = 128
						)
						var wg sync.WaitGroup
						for w := range workers {
							wg.Go(func() {
								defer GinkgoRecover()
								for c := range commits {
									start := telem.TimeStamp(
										c*workers+w+1,
									) * telem.SecondTS
									w := MustSucceed(
										db.OpenWriter(ctx, domain.WriterConfig{
											Start:            start,
											End:              start + 1,
											EnableAutoCommit: new(false),
										}),
									)
									MustSucceed(w.Write([]byte{1}))
									Expect(
										w.CommitPrefix(ctx, start+1, w.Len(), nil),
									).To(Succeed())
									Expect(w.Close()).To(Succeed())
								}
							})
						}
						wg.Wait()
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        5 * telem.Byte,
							GCThreshold:     0,
							Instrumentation: PanicLogger(),
						}))
						Expect(MustSucceed(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						)).To(HaveLen(workers * commits))
					})
				}

				It(
					"Should run writes in the order they prepare",
					func(ctx SpecContext) {
						entered := make(chan struct{}, 1)
						released, release := context.WithTimeout(ctx, 10*time.Second)
						DeferCleanup(release)
						cfg := domain.Config{
							FS:              openFS(),
							FileSize:        5 * telem.Byte,
							GCThreshold:     0,
							Instrumentation: PanicLogger(),
						}
						cfg.OnHistoryChange = func(context.Context, telem.TimeRange) {
							defer GinkgoRecover()
							entered <- struct{}{}
							Eventually(
								released.Done(),
								10*time.Second,
							).Should(BeClosed())
						}
						ordered := MustOpen(domain.Open(cfg))
						write := func(start telem.TimeStamp) error {
							w, err := ordered.OpenWriter(ctx, domain.WriterConfig{
								Start:            start,
								End:              start + 1,
								EnableAutoCommit: new(false),
							})
							if err != nil {
								return err
							}
							if _, err = w.Write([]byte{1}); err != nil {
								return err
							}
							if err = w.CommitPrefix(
								ctx,
								start+1,
								w.Len(),
								nil,
							); err != nil {
								return err
							}
							return w.Close()
						}
						Expect(write(20 * telem.SecondTS)).To(Succeed())

						older, newer := make(chan error, 1), make(chan error, 1)
						go func() { older <- write(10 * telem.SecondTS) }()
						Eventually(entered).Should(Receive())
						go func() { newer <- write(30 * telem.SecondTS) }()
						Consistently(newer, 50*time.Millisecond).ShouldNot(Receive())
						release()
						Eventually(older).Should(Receive(BeNil()))
						Eventually(newer).Should(Receive(BeNil()))

						Expect(ordered.Close()).To(Succeed())
						cfg.OnHistoryChange = nil
						ordered = MustOpen(domain.Open(cfg))
						Expect(MustSucceed(
							testutil.ReadDomain(ctx, ordered, telem.TimeRangeMax),
						)).To(HaveLen(3))
					},
				)
			})

			Describe("DB Persist", func() {
				It("Should write the commits of an open writer to the index file", func(
					ctx SpecContext,
				) {
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						Start:                    10 * telem.SecondTS,
						EnableAutoCommit:         new(true),
						AutoIndexPersistInterval: telem.Hour,
					}))
					MustSucceed(w.Write([]byte{10, 11}))
					Expect(
						w.CommitPrefix(ctx, 11*telem.SecondTS+1, w.Len(), nil),
					).To(Succeed())
					// persisted reads what a DB opened on the same files sees.
					persisted := func() []byte {
						GinkgoHelper()
						probe := MustSucceed(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        5 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						defer func() { Expect(probe.Close()).To(Succeed()) }()
						return MustSucceed(
							testutil.ReadDomain(ctx, probe, telem.TimeRangeMax),
						)
					}
					Expect(persisted()).To(BeEmpty())
					Expect(db.Persist()).To(Succeed())
					Expect(persisted()).To(Equal([]byte{10, 11}))
					Expect(w.Close()).To(Succeed())
				})
			})

			Describe("Happy path", func() {
				It("Should persist the index", func(ctx SpecContext) {
					By("Writing some data")
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(15*telem.SecondTS+1),
						[]byte{10, 11, 12, 13, 14, 15},
					)
					writeDomain(
						ctx,
						db,
						(20 * telem.SecondTS).Range(23*telem.SecondTS+1),
						[]byte{20, 21, 22, 23},
					)
					writeDomain(
						ctx,
						db,
						(26 * telem.SecondTS).Range(30*telem.SecondTS+1),
						[]byte{26, 27, 30},
					)
					writeDomain(
						ctx,
						db,
						(40 * telem.SecondTS).Range(42*telem.SecondTS+1),
						[]byte{40, 41, 42},
					)

					By("Deleting some data")
					MustSucceed(db.Delete(
						ctx,
						(12 * telem.SecondTS).Range(15*telem.SecondTS),
						fixedOffset(2),
						fixedOffset(5),
					))
					MustSucceed(db.Delete(
						ctx,
						(27 * telem.SecondTS).Range(30*telem.SecondTS),
						fixedOffset(1),
						fixedOffset(2),
					))

					By("Re-opening the database")
					Expect(db.Close()).To(Succeed())
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        5 * telem.Byte,
						GCThreshold:     0,
						Instrumentation: PanicLogger(),
					}))

					By("Asserting that the data is still there")
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					r := MustSucceed(i.OpenReader(ctx))
					buf := make([]byte, 2)

					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{10, 11}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 1)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{15}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 4)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{20, 21, 22, 23}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 1)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{26}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 1)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{30}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 3)
					MustSucceed(r.ReadAt(buf, 0))
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{40, 41, 42}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It("Should persist an empty index", func(ctx SpecContext) {
					Expect(db.Close()).To(Succeed())
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})
			})

			Describe("Buffer reuse", func() {
				var hooked *hookedFS
				reopen := func(fs xfs.FS) {
					GinkgoHelper()
					Expect(db.Close()).To(Succeed())
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        telem.Megabyte,
						GCThreshold:     0,
						Instrumentation: PanicLogger(),
					}))
				}
				openWriter := func(
					ctx SpecContext,
					start telem.TimeStamp,
					data []byte,
				) *domain.Writer {
					GinkgoHelper()
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						End:              start + 3*telem.SecondTS,
						EnableAutoCommit: new(false),
					}))
					Expect(w.SetStart(start)).To(Succeed())
					MustSucceed(w.Write(data))
					return w
				}
				expectDomains := func(
					ctx SpecContext,
					data []byte,
					ranges ...telem.TimeRange,
				) {
					GinkgoHelper()
					reopen(fs)
					Expect(
						testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
					).To(Equal(data))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					persisted := make([]telem.TimeRange, 0, len(ranges))
					for ok := i.SeekFirst(ctx); ok; ok = i.Next() {
						persisted = append(persisted, i.TimeRange())
					}
					Expect(i.Close()).To(Succeed())
					Expect(persisted).To(Equal(ranges))
				}
				BeforeEach(func() {
					hooked = &hookedFS{FS: fs}
					reopen(hooked)
				})

				It(
					"Should keep a blocked write intact while another write prepares",
					func(ctx SpecContext) {
						w1 := openWriter(ctx, 10*telem.SecondTS, []byte{1, 2})
						Expect(
							w1.CommitPrefix(ctx, 12*telem.SecondTS, w1.Len(), nil),
						).To(Succeed())
						w2 := openWriter(ctx, 20*telem.SecondTS, []byte{3, 4})
						Expect(
							w2.CommitPrefix(ctx, 22*telem.SecondTS, w2.Len(), nil),
						).To(Succeed())
						MustSucceed(w1.Write([]byte{5}))
						MustSucceed(w2.Write([]byte{6}))

						entered := make(chan struct{}, 2)
						released, release := context.WithTimeout(ctx, 10*time.Second)
						DeferCleanup(release)
						hooked.write = func(p []byte) error {
							encoded := slices.Clone(p)
							entered <- struct{}{}
							<-released.Done()
							if !slices.Equal(p, encoded) {
								return errors.New("buffer changed before its write")
							}
							return nil
						}
						done := make(chan error, 2)
						go func() { done <- w1.CommitPrefix(ctx, 13*telem.SecondTS, w1.Len(), nil) }()
						Eventually(entered).Should(Receive())
						go func() { done <- w2.CommitPrefix(ctx, 23*telem.SecondTS, w2.Len(), nil) }()
						Consistently(done, 50*time.Millisecond).ShouldNot(Receive())
						release()
						Eventually(done).Should(Receive(BeNil()))
						Eventually(done).Should(Receive(BeNil()))
						hooked.write = nil

						Expect(w1.Close()).To(Succeed())
						Expect(w2.Close()).To(Succeed())
						expectDomains(
							ctx,
							[]byte{1, 2, 5, 3, 4, 6},
							(10 * telem.SecondTS).Range(13*telem.SecondTS),
							(20 * telem.SecondTS).Range(23*telem.SecondTS),
						)
					},
				)

				It(
					"Should persist every pointer after a failed write",
					func(ctx SpecContext) {
						w := openWriter(ctx, 10*telem.SecondTS, []byte{1, 2})
						Expect(
							w.CommitPrefix(ctx, 12*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						MustSucceed(w.Write([]byte{3}))

						hooked.write = func([]byte) error { return ErrFault }
						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
						).To(MatchError(ErrFault))
						hooked.write = nil

						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						expectDomains(
							ctx,
							[]byte{1, 2, 3},
							(10 * telem.SecondTS).Range(13*telem.SecondTS),
						)
					},
				)

				It(
					"Should succeed when a first commit retries after a failed write",
					func(ctx SpecContext) {
						w := openWriter(ctx, 10*telem.SecondTS, []byte{1, 2})
						hooked.write = func([]byte) error { return ErrFault }
						Expect(
							w.CommitPrefix(ctx, 12*telem.SecondTS, w.Len(), nil),
						).To(MatchError(ErrFault))
						hooked.write = nil

						Expect(
							w.CommitPrefix(ctx, 12*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						expectDomains(
							ctx,
							[]byte{1, 2},
							(10 * telem.SecondTS).Range(13*telem.SecondTS),
						)
					},
				)

				writeSecond := func(ctx SpecContext, second int) error {
					start := telem.TimeStamp(second) * telem.SecondTS
					return testutil.WriteDomain(
						ctx,
						db,
						start.Range(start+1),
						[]byte{byte(second)},
					)
				}
				secondRanges := func(seconds ...int) []telem.TimeRange {
					ranges := make([]telem.TimeRange, len(seconds))
					for i, second := range seconds {
						start := telem.TimeStamp(second) * telem.SecondTS
						ranges[i] = start.Range(start + 1)
					}
					return ranges
				}
				// failFirstWrite blocks the next index write until release, then fails
				// it. entered receives once that write starts.
				failFirstWrite := func(
					ctx SpecContext,
				) (<-chan struct{}, context.CancelFunc) {
					entered := make(chan struct{}, 1)
					released, release := context.WithTimeout(ctx, 10*time.Second)
					DeferCleanup(release)
					var blocked atomic.Bool
					hooked.write = func([]byte) error {
						if blocked.Swap(true) {
							return nil
						}
						defer GinkgoRecover()
						entered <- struct{}{}
						Eventually(released.Done(), 10*time.Second).Should(BeClosed())
						return ErrFault
					}
					return entered, release
				}

				It(
					"Should write only the pointers after the last persist",
					func(ctx SpecContext) {
						var written []int
						hooked.write = func(p []byte) error {
							written = append(written, len(p))
							return nil
						}
						for second := 1; second <= 4; second++ {
							Expect(writeSecond(ctx, second)).To(Succeed())
						}
						hooked.write = nil
						Expect(written).To(HaveLen(4))
						Expect(written).To(HaveEach(written[0]))
						expectDomains(
							ctx,
							[]byte{1, 2, 3, 4},
							secondRanges(1, 2, 3, 4)...,
						)
					},
				)

				It(
					"Should rewrite the pointers a failed write left out",
					func(ctx SpecContext) {
						Expect(writeSecond(ctx, 1)).To(Succeed())
						hooked.write = func([]byte) error { return ErrFault }
						Expect(writeSecond(ctx, 2)).To(MatchError(ErrFault))
						hooked.write = nil
						Expect(writeSecond(ctx, 3)).To(Succeed())
						expectDomains(ctx, []byte{1, 2, 3}, secondRanges(1, 2, 3)...)
					},
				)

				It(
					"Should keep a queued write after an earlier write fails",
					func(ctx SpecContext) {
						prepared := make(chan struct{}, 1)
						Expect(db.Close()).To(Succeed())
						// A domain inserted before the last one notifies the history
						// change after its write prepares and before it runs.
						db = MustOpen(domain.Open(domain.Config{
							FS:              hooked,
							FileSize:        telem.Megabyte,
							Instrumentation: PanicLogger(),
							OnHistoryChange: func(context.Context, telem.TimeRange) {
								prepared <- struct{}{}
							},
						}))
						Expect(writeSecond(ctx, 1)).To(Succeed())
						entered, release := failFirstWrite(ctx)
						earlier, queued := make(chan error, 1), make(chan error, 1)
						go func() { earlier <- writeSecond(ctx, 3) }()
						Eventually(entered).Should(Receive())
						go func() { queued <- writeSecond(ctx, 2) }()
						Eventually(prepared).Should(Receive())
						release()
						Eventually(earlier).Should(Receive(MatchError(ErrFault)))
						Eventually(queued).Should(Receive(BeNil()))
						hooked.write = nil
						expectDomains(
							ctx,
							[]byte{1, 2, 3},
							secondRanges(1, 2, 3)...,
						)
					},
				)

				It(
					"Should keep a queued write that follows a full rewrite",
					func(ctx SpecContext) {
						prepared := make(chan struct{}, 1)
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              hooked,
							FileSize:        telem.Megabyte,
							Instrumentation: PanicLogger(),
							OnHistoryChange: func(context.Context, telem.TimeRange) {
								prepared <- struct{}{}
							},
						}))
						Expect(writeSecond(ctx, 2)).To(Succeed())
						entered, release := failFirstWrite(ctx)
						failed := make(chan error, 1)
						go func() { failed <- writeSecond(ctx, 4) }()
						Eventually(entered).Should(Receive())
						// The first domain rewrites every pointer, then the third
						// queues a partial write behind it.
						rewrite, partial := make(chan error, 1), make(chan error, 1)
						go func() { rewrite <- writeSecond(ctx, 1) }()
						Eventually(prepared).Should(Receive())
						go func() { partial <- writeSecond(ctx, 3) }()
						Eventually(prepared).Should(Receive())
						release()
						Eventually(failed).Should(Receive(MatchError(ErrFault)))
						Eventually(rewrite).Should(Receive(BeNil()))
						Eventually(partial).Should(Receive(BeNil()))
						hooked.write = nil
						expectDomains(
							ctx,
							[]byte{1, 2, 3, 4},
							secondRanges(1, 2, 3, 4)...,
						)
					},
				)

				It(
					"Should keep a delete queued behind a failed write",
					func(ctx SpecContext) {
						Expect(writeSecond(ctx, 1)).To(Succeed())
						Expect(writeSecond(ctx, 2)).To(Succeed())
						entered, release := failFirstWrite(ctx)
						failed := make(chan error, 1)
						go func() { failed <- writeSecond(ctx, 4) }()
						Eventually(entered).Should(Receive())
						deleted := make(chan error, 1)
						// The start resolver is the last call into the spec before the
						// delete takes the index lock and prepares its write. Nothing
						// that the spec holds can stop the delete after it.
						resolved := make(chan struct{})
						start := func(
							ctx context.Context,
							domainStart, ts telem.TimeStamp,
						) (telem.Size, telem.TimeStamp, error) {
							close(resolved)
							return fixedOffset(0)(ctx, domainStart, ts)
						}
						go func() {
							_, err := db.Delete(
								ctx,
								(2 * telem.SecondTS).Range(3*telem.SecondTS),
								start,
								fixedOffset(0),
							)
							deleted <- err
						}()
						Eventually(resolved).Should(BeClosed())
						// The delete waits behind the failed write until release.
						Consistently(deleted, 200*time.Millisecond).
							ShouldNot(Receive())
						release()
						Eventually(failed).Should(Receive(MatchError(ErrFault)))
						Eventually(deleted).Should(Receive(BeNil()))
						hooked.write = nil
						expectDomains(ctx, []byte{1, 4}, secondRanges(1, 4)...)
					},
				)

				It(
					"Should keep a close queued behind a failed write",
					func(ctx SpecContext) {
						Expect(writeSecond(ctx, 1)).To(Succeed())
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start:                    10 * telem.SecondTS,
							EnableAutoCommit:         new(true),
							AutoIndexPersistInterval: telem.Hour,
						}))
						MustSucceed(w.Write([]byte{10, 11}))
						Expect(
							w.CommitPrefix(ctx, 11*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						MustSucceed(w.Write([]byte{12}))
						Expect(
							w.CommitPrefix(ctx, 12*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						entered, release := failFirstWrite(ctx)
						failed := make(chan error, 1)
						go func() { failed <- writeSecond(ctx, 20) }()
						Eventually(entered).Should(Receive())
						closed := make(chan error, 1)
						go func() { closed <- w.Close() }()
						Consistently(closed, 50*time.Millisecond).ShouldNot(Receive())
						release()
						Eventually(failed).Should(Receive(MatchError(ErrFault)))
						Eventually(closed).Should(Receive(BeNil()))
						hooked.write = nil
						expectDomains(
							ctx,
							[]byte{1, 10, 11, 12, 20},
							secondRanges(1)[0],
							(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
							secondRanges(20)[0],
						)
					},
				)

				It(
					"Should persist an earlier unpersisted commit on a delete",
					func(ctx SpecContext) {
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
							[]byte{10, 11, 12},
						)
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(35*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35},
						)
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start:                    20 * telem.SecondTS,
							EnableAutoCommit:         new(true),
							AutoIndexPersistInterval: telem.Hour,
						}))
						MustSucceed(w.Write([]byte{20, 21}))
						Expect(
							w.CommitPrefix(ctx, 21*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						// The writer persisted its first commit, so it keeps the
						// second.
						MustSucceed(w.Write([]byte{22, 23}))
						Expect(
							w.CommitPrefix(ctx, 23*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 32*telem.SecondTS + 1,
								End:   34*telem.SecondTS + 1,
							},
							fixedOffset(3),
							fixedOffset(5),
						))
						// Failing the persist of the writer's close leaves the index
						// that the delete wrote.
						hooked.write = func([]byte) error { return ErrFault }
						Expect(w.Close()).To(MatchError(ErrFault))
						hooked.write = nil
						reopen(fs)
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{10, 11, 12, 20, 21, 22, 23, 30, 31, 32, 35}))
					},
				)

				It(
					"Should persist a shorter index than the last write",
					func(ctx SpecContext) {
						for _, start := range []telem.TimeStamp{10, 20, 30, 40} {
							Expect(testutil.WriteDomain(
								ctx,
								db,
								(start * telem.SecondTS).Range(
									(start+2)*telem.SecondTS,
								),
								[]byte{byte(start), byte(start + 1)},
							)).To(Succeed())
						}

						MustSucceed(db.Delete(
							ctx,
							(20 * telem.SecondTS).Range(32*telem.SecondTS),
							fixedOffset(0),
							fixedOffset(2),
						))

						expectDomains(
							ctx,
							[]byte{10, 11, 40, 41},
							(10 * telem.SecondTS).Range(12*telem.SecondTS),
							(40 * telem.SecondTS).Range(42*telem.SecondTS),
						)
					},
				)
			})
		})
	}
})

var _ = Describe("Writer Persist", func() {
	It("Should write the index, so that a DB opened on the files sees each commit "+
		"before it", func(ctx SpecContext) {
		fs := xfs.NewMem()
		open := func() *domain.DB {
			GinkgoHelper()
			return MustOpen(domain.Open(domain.Config{
				FS:              fs,
				Instrumentation: PanicLogger(),
			}))
		}
		stored := func() []byte {
			GinkgoHelper()
			db := open()
			defer func() { Expect(db.Close()).To(Succeed()) }()
			return MustSucceed(testutil.ReadDomain(ctx, db, telem.TimeRangeMax))
		}
		db := open()
		w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
			End:                      20 * telem.SecondTS,
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		}))
		Expect(w.SetStart(10 * telem.SecondTS)).To(Succeed())
		MustSucceed(w.Write([]byte{1, 2}))
		Expect(w.CommitPrefix(ctx, 12*telem.SecondTS, w.Len(), nil)).To(Succeed())
		Expect(w.Persist()).To(Succeed())
		Expect(stored()).To(Equal([]byte{1, 2}))
		Expect(w.Close()).To(Succeed())
		Expect(db.Close()).To(Succeed())
	})
})

var _ = Describe("Index replace", func() {
	var (
		hooked *hookedFS
		// current is the DB that a BeforeEach opens and its spec closes.
		current *domain.DB
	)
	BeforeEach(func() { hooked = &hookedFS{FS: xfs.NewMem()} })
	open := func() *domain.DB {
		GinkgoHelper()
		return MustSucceed(domain.Open(domain.Config{
			FS:              hooked,
			Instrumentation: PanicLogger(),
		}))
	}
	write := func(ctx SpecContext, db *domain.DB, start telem.TimeStamp) {
		GinkgoHelper()
		writeDomain(ctx, db, start.SpanRange(telem.Second), []byte{1, 2, 3, 4})
	}
	starts := func(ctx SpecContext, db *domain.DB) []telem.TimeStamp {
		GinkgoHelper()
		iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
		var read []telem.TimeStamp
		for ok := iter.SeekFirst(ctx); ok; ok = iter.Next() {
			read = append(read, iter.TimeRange().Start)
		}
		Expect(iter.Close()).To(Succeed())
		return read
	}
	It(
		"Should write an append in place, also first after an Open",
		func(ctx SpecContext) {
			db := open()
			write(ctx, db, 10*telem.SecondTS)
			write(ctx, db, 20*telem.SecondTS)
			Expect(db.Close()).To(Succeed())
			db = DeferClose(open())
			write(ctx, db, 30*telem.SecondTS)
			Expect(hooked.replaces.Load()).To(BeZero())
		},
	)
	// commit opens a writer at start, which writes and commits one byte each second
	// until end, and returns it open.
	commit := func(
		ctx SpecContext,
		db *domain.DB,
		start, end telem.TimeStamp,
	) *domain.Writer {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
			Start:            start,
			End:              end + telem.SecondTS,
			EnableAutoCommit: new(false),
		}))
		for at := start + telem.SecondTS; at <= end; at += telem.SecondTS {
			MustSucceed(w.Write([]byte{1}))
			Expect(w.CommitPrefix(ctx, at, w.Len(), nil)).To(Succeed())
		}
		return w
	}
	It("Should write each commit of the last domain in place", func(ctx SpecContext) {
		db := DeferClose(open())
		write(ctx, db, 10*telem.SecondTS)
		w := commit(ctx, db, 20*telem.SecondTS, 23*telem.SecondTS)
		Expect(w.Close()).To(Succeed())
		Expect(hooked.replaces.Load()).To(BeZero())
	})
	It(
		"Should replace the file for a commit before the last domain",
		func(ctx SpecContext) {
			db := DeferClose(open())
			w := commit(ctx, db, 10*telem.SecondTS, 11*telem.SecondTS)
			write(ctx, db, 20*telem.SecondTS)
			MustSucceed(w.Write([]byte{1}))
			Expect(w.CommitPrefix(ctx, 12*telem.SecondTS, w.Len(), nil)).To(Succeed())
			Expect(w.Close()).To(Succeed())
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
		},
	)
	It("Should replace the file for a delete of a domain", func(ctx SpecContext) {
		db := open()
		for _, start := range []telem.TimeStamp{10, 20, 30} {
			write(ctx, db, start*telem.SecondTS)
		}
		MustSucceed(db.Delete(
			ctx,
			(20 * telem.SecondTS).SpanRange(telem.Second),
			fixedOffsetAndTimeStamp(0, 20*telem.SecondTS),
			fixedOffsetAndTimeStamp(0, 21*telem.SecondTS),
		))
		Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
		Expect(db.Close()).To(Succeed())
		db = DeferClose(open())
		Expect(starts(ctx, db)).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS,
			30 * telem.SecondTS,
		}))
	})
	Describe("A failed open of the replaced file", func() {
		BeforeEach(func(ctx SpecContext) {
			db := open()
			write(ctx, db, 10*telem.SecondTS)
			write(ctx, db, 30*telem.SecondTS)
			hooked.failOpens.Store(1)
			Expect(testutil.WriteDomain(
				ctx,
				db,
				(20 * telem.SecondTS).SpanRange(telem.Second),
				[]byte{1, 2, 3, 4},
			)).To(MatchError(ErrFault))
			current = db
		})
		It("Should let the next commit persist", func(ctx SpecContext) {
			write(ctx, current, 40*telem.SecondTS)
			Expect(current.Close()).To(Succeed())
			db := DeferClose(open())
			Expect(starts(ctx, db)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				20 * telem.SecondTS,
				30 * telem.SecondTS,
				40 * telem.SecondTS,
			}))
		})
		It("Should let the DB close", func() {
			Expect(current.Close()).To(Succeed())
		})
	})
	It(
		"Should open the file again for a write in place after a failed open of it",
		func(ctx SpecContext) {
			db := open()
			write(ctx, db, 10*telem.SecondTS)
			write(ctx, db, 20*telem.SecondTS)
			hooked.failOpens.Store(1)
			deleted := (20 * telem.SecondTS).SpanRange(telem.Second)
			changes, err := db.Delete(
				ctx,
				deleted,
				fixedOffsetAndTimeStamp(0, 20*telem.SecondTS),
				fixedOffsetAndTimeStamp(0, 21*telem.SecondTS),
			)
			Expect(err).To(MatchError(ErrFault))
			Expect(changes).To(Equal([]telem.TimeRange{deleted}))
			write(ctx, db, 30*telem.SecondTS)
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(db.Close()).To(Succeed())
			db = DeferClose(open())
			Expect(starts(ctx, db)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				30 * telem.SecondTS,
			}))
		},
	)
	It(
		"Should replace the file for a write before its last pointer",
		func(ctx SpecContext) {
			db := open()
			write(ctx, db, 10*telem.SecondTS)
			write(ctx, db, 30*telem.SecondTS)
			write(ctx, db, 20*telem.SecondTS)
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(db.Close()).To(Succeed())
			db = DeferClose(open())
			Expect(starts(ctx, db)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				20 * telem.SecondTS,
				30 * telem.SecondTS,
			}))
		},
	)
	It(
		"Should replace the file at the first write after an Open drops a torn tail",
		func(ctx SpecContext) {
			db := open()
			write(ctx, db, 10*telem.SecondTS)
			write(ctx, db, 20*telem.SecondTS)
			Expect(db.Close()).To(Succeed())
			f := MustSucceed(hooked.FS.Open("index.domain", os.O_WRONLY))
			MustSucceed(f.WriteAt(make([]byte, 26), 52))
			Expect(f.Close()).To(Succeed())
			db = DeferClose(open())
			write(ctx, db, 30*telem.SecondTS)
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(hooked.FS.Stat("index.domain")).To(HaveField("Size()", int64(78)))
		},
	)

	Describe("A data file that does not exist", func() {
		const (
			second = "data file 2.domain does not exist, with the samples of " +
				"[1970-01-01T00:00:20Z - :21 (1s)]"
			third = "data file 3.domain does not exist, with the samples of " +
				"[1970-01-01T00:00:30Z - :31 (1s)]"
		)
		// Each domain fills a data file of its own.
		var (
			fs   *FaultyFS
			errs []error
		)
		// beMissing matches the report of the lost files, with text for each of them.
		beMissing := func(text ...string) types.GomegaMatcher {
			return SatisfyAll(
				Satisfy(func(err error) bool {
					return errors.Is(err, domain.ErrFileMissing)
				}),
				HaveField("Error()", Equal(strings.Join(text, "\n"))),
			)
		}
		openFull := func() *domain.DB {
			GinkgoHelper()
			return MustSucceed(domain.Open(domain.Config{
				FS:              fs,
				FileSize:        telem.Byte,
				Instrumentation: PanicLogger(),
				ErrorHandler:    func(err error) { errs = append(errs, err) },
			}))
		}
		BeforeEach(func(ctx SpecContext) {
			fs, errs = WrapFaultyFS(xfs.NewMem()), nil
			db := openFull()
			for _, start := range []telem.TimeStamp{10, 20, 30} {
				write(ctx, db, start*telem.SecondTS)
			}
			Expect(db.Close()).To(Succeed())
			Expect(errs).To(BeEmpty())
		})

		It("Should not stop the writes of the whole index, and report it once", func(
			ctx SpecContext,
		) {
			Expect(fs.Remove("2.domain")).To(Succeed())
			db := openFull()
			write(ctx, db, 15*telem.SecondTS)
			write(ctx, db, 25*telem.SecondTS)
			write(ctx, db, 40*telem.SecondTS)
			Expect(errs).To(ConsistOf(beMissing(second)))
			Expect(db.Close()).To(Succeed())

			db = DeferClose(openFull())
			Expect(starts(ctx, db)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS,
				15 * telem.SecondTS,
				20 * telem.SecondTS,
				25 * telem.SecondTS,
				30 * telem.SecondTS,
				40 * telem.SecondTS,
			}))
		})

		It(
			"Should report the lost files again when they change",
			func(ctx SpecContext) {
				db := DeferClose(openFull())
				Expect(fs.Remove("2.domain")).To(Succeed())
				write(ctx, db, 15*telem.SecondTS)
				Expect(fs.Remove("3.domain")).To(Succeed())
				write(ctx, db, 16*telem.SecondTS)
				write(ctx, db, 17*telem.SecondTS)
				for _, start := range []telem.TimeStamp{20, 30} {
					MustSucceed(db.Delete(
						ctx,
						(start * telem.SecondTS).SpanRange(telem.Second),
						fixedOffset(0),
						fixedOffset(0),
					))
				}
				write(ctx, db, 18*telem.SecondTS)
				Expect(errs).To(HaveExactElements(
					beMissing(second),
					beMissing(second, third),
					beMissing(third),
				))
			},
		)

		// stored is an entry of the index file: a range in seconds and its data file.
		type stored struct {
			start, end telem.TimeStamp
			file       uint16
		}
		// writeIndex writes entries as the whole index file.
		writeIndex := func(entries ...stored) {
			GinkgoHelper()
			b := make([]byte, 26*len(entries))
			for i, e := range entries {
				ptr := b[26*i:]
				binary.LittleEndian.PutUint64(ptr, uint64(e.start*telem.SecondTS))
				binary.LittleEndian.PutUint64(ptr[8:], uint64(e.end*telem.SecondTS))
				binary.LittleEndian.PutUint16(ptr[16:], e.file)
				binary.LittleEndian.PutUint32(ptr[18:], uint32(i))
				binary.LittleEndian.PutUint32(ptr[22:], 1)
			}
			Expect(xfs.WriteFile(fs, "index.domain", b)).To(Succeed())
		}
		DescribeTable("Should name the ranges of the lost file",
			func(ctx SpecContext, ranges string, entries ...stored) {
				writeIndex(entries...)
				Expect(fs.Remove("2.domain")).To(Succeed())
				db := DeferClose(openFull())
				write(ctx, db, 50*telem.SecondTS)
				Expect(errs).To(ConsistOf(beMissing(
					"data file 2.domain does not exist, with the samples of " + ranges,
				)))
			},
			Entry("as one over the gaps between its domains",
				"[1970-01-01T00:00:10Z - :31 (21s)]",
				stored{10, 11, 2}, stored{20, 21, 2}, stored{30, 31, 2},
				stored{59, 60, 1},
			),
			Entry("apart from a domain of another file",
				"[1970-01-01T00:00:10Z - :11 (1s) 1970-01-01T00:00:30Z - :31 (1s)]",
				stored{10, 11, 2}, stored{20, 21, 1}, stored{30, 31, 2},
				stored{59, 60, 1},
			),
			Entry("apart from a domain that is out of reads",
				"[1970-01-01T00:00:10Z - :11 (1s) 1970-01-01T00:00:30Z - :31 (1s)]",
				stored{10, 11, 2}, stored{0, 21, 2}, stored{30, 31, 2},
				stored{59, 60, 1},
			),
			Entry("and the number of the ranges after the eighth",
				"["+strings.Join([]string{
					"1970-01-01T00:00:01Z - :02 (1s)",
					"1970-01-01T00:00:05Z - :06 (1s)",
					"1970-01-01T00:00:09Z - :10 (1s)",
					"1970-01-01T00:00:13Z - :14 (1s)",
					"1970-01-01T00:00:17Z - :18 (1s)",
					"1970-01-01T00:00:21Z - :22 (1s)",
					"1970-01-01T00:00:25Z - :26 (1s)",
					"1970-01-01T00:00:29Z - :30 (1s)",
				}, " ")+"] and 2 more",
				stored{1, 2, 2}, stored{3, 4, 1}, stored{5, 6, 2}, stored{7, 8, 1},
				stored{9, 10, 2}, stored{11, 12, 1}, stored{13, 14, 2},
				stored{15, 16, 1}, stored{17, 18, 2}, stored{19, 20, 1},
				stored{21, 22, 2}, stored{23, 24, 1}, stored{25, 26, 2},
				stored{27, 28, 1}, stored{29, 30, 2}, stored{31, 32, 1},
				stored{33, 34, 2}, stored{35, 36, 1}, stored{37, 38, 2},
				stored{59, 60, 1},
			),
		)

		It("Should name each lost file once, in the order of the index, among many "+
			"files", func(ctx SpecContext) {
			const many = 10
			entries := make([]stored, 0, many+3)
			lines := make([]string, 0, many)
			for i := range telem.TimeStamp(many) {
				file := uint16(20 + i)
				entries = append(entries, stored{2*i + 1, 2*i + 2, file})
				lines = append(lines, fmt.Sprintf(
					"data file %d.domain does not exist, with the samples of "+
						"[1970-01-01T00:00:%02dZ - :%02d (1s)]",
					file,
					2*i+1,
					2*i+2,
				))
			}
			entries = append(entries, stored{30, 31, 20}, stored{32, 33, 29})
			lines[0] = "data file 20.domain does not exist, with the samples of " +
				"[1970-01-01T00:00:01Z - :02 (1s) 1970-01-01T00:00:30Z - :31 (1s)]"
			lines[many-1] = "data file 29.domain does not exist, with the samples of " +
				"[1970-01-01T00:00:19Z - :20 (1s) 1970-01-01T00:00:32Z - :33 (1s)]"
			writeIndex(append(entries, stored{59, 60, 1})...)
			db := DeferClose(openFull())
			write(ctx, db, 50*telem.SecondTS)
			Expect(errs).To(ConsistOf(beMissing(lines...)))
		})

		It("Should name the range of a lost file whose domain starts at 0", func(
			ctx SpecContext,
		) {
			db := DeferClose(openFull())
			write(ctx, db, 0)
			Expect(errs).To(BeEmpty())
			Expect(fs.Remove("4.domain")).To(Succeed())
			MustSucceed(db.Delete(
				ctx,
				(20 * telem.SecondTS).SpanRange(telem.Second),
				fixedOffset(0),
				fixedOffset(0),
			))
			Expect(errs).To(ConsistOf(beMissing(
				"data file 4.domain does not exist, with the samples of " +
					"[1970-01-01T00:00:00Z - :01 (1s)]",
			)))
		})

		It("Should not need a handler", func(ctx SpecContext) {
			Expect(fs.Remove("2.domain")).To(Succeed())
			db := DeferClose(MustSucceed(domain.Open(domain.Config{
				FS:              fs,
				FileSize:        telem.Byte,
				Instrumentation: PanicLogger(),
			})))
			write(ctx, db, 15*telem.SecondTS)
			Expect(starts(ctx, db)).To(HaveLen(4))
		})

		It("Should still fail the write when a data file that exists fails", func(
			ctx SpecContext,
		) {
			db := DeferClose(openFull())
			fs.SetOptions(WithFailOpen("2.domain"))
			Expect(testutil.WriteDomain(
				ctx,
				db,
				(15 * telem.SecondTS).SpanRange(telem.Second),
				[]byte{1},
			)).To(MatchError(ErrFault))
			Expect(errs).To(BeEmpty())
			fs.SetOptions()
		})
	})
})
