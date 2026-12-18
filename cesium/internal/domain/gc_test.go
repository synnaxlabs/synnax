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
	"math"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openGate parks the first open of 1.domain after it is armed until release closes,
// and reports each later open of 1.domain on opened.
type openGate struct {
	fs.FS
	armed   atomic.Bool
	parked  atomic.Bool
	entered chan struct{}
	release chan struct{}
	opened  chan struct{}
}

func newOpenGate(base fs.FS) *openGate {
	return &openGate{
		FS:      base,
		entered: make(chan struct{}),
		release: make(chan struct{}),
		opened:  make(chan struct{}, 1),
	}
}

func (g *openGate) Open(name string, flag int) (fs.File, error) {
	if name == "1.domain" {
		if g.armed.CompareAndSwap(true, false) {
			g.parked.Store(true)
			close(g.entered)
			<-g.release
		} else if g.parked.Load() {
			select {
			case g.opened <- struct{}{}:
			default:
			}
		}
	}
	return g.FS.Open(name, flag)
}

var _ = Describe("Garbage Collection", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db *domain.DB
				fs fs.FS
			)
			BeforeEach(func() {
				fs = openFS()
			})

			Context("An iterator seeks before the collection", func() {
				var (
					i      *domain.Iterator
					gate   *openGate
					first  = (10 * telem.SecondTS).Range(14 * telem.SecondTS)
					second = (20 * telem.SecondTS).Range(26 * telem.SecondTS)
					data   = []byte{20, 21, 22, 23, 24, 25}
				)
				BeforeEach(func(ctx SpecContext) {
					gate = newOpenGate(fs)
					db = MustOpen(domain.Open(domain.Config{
						FS:              gate,
						FileSize:        9 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(ctx, db, first, []byte{10, 11, 12, 13})
					writeDomain(ctx, db, second, data)
					i = DeferClose(
						db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
					)
					Expect(i.SeekGE(ctx, second.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						first,
						fixedOffset(0),
						fixedOffset(4),
					))
				})
				expectRead := func(ctx SpecContext, want []byte) {
					GinkgoHelper()
					r := MustOpen(i.OpenReader(ctx))
					Expect(r.Size()).To(Equal(telem.Size(len(want))))
					read := make([]byte, len(want))
					MustSucceed(r.ReadAt(read, 0))
					Expect(read).To(Equal(want))
				}

				It("Should read its domain at the new offset", func(ctx SpecContext) {
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(6)))
					expectRead(ctx, data)
				})

				It("Should read the old offset if no collection ran", func(
					ctx SpecContext,
				) {
					MustSucceed(db.Delete(
						ctx,
						(23 * telem.SecondTS).Range(26*telem.SecondTS),
						fixedOffset(3),
						fixedOffset(6),
					))
					expectRead(ctx, data)
				})

				It("Should fail after a delete cuts the end of the domain", func(
					ctx SpecContext,
				) {
					MustSucceed(db.Delete(
						ctx,
						(23 * telem.SecondTS).Range(26*telem.SecondTS),
						fixedOffset(3),
						fixedOffset(6),
					))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(i.OpenReader(ctx)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					Expect(i.SeekGE(ctx, second.Start)).To(BeTrue())
					expectRead(ctx, data[:3])
				})

				It("Should open the current file for a reader during GC", func(
					ctx SpecContext,
				) {
					gate.armed.Store(true)
					collected := make(chan error, 1)
					go func() { collected <- db.GarbageCollect(ctx) }()
					Eventually(gate.entered).Should(BeClosed())
					type result struct {
						r   domain.RangeReader
						err error
					}
					opened := make(chan result, 1)
					go func() {
						r, err := i.OpenReader(ctx)
						opened <- result{r: r, err: err}
					}()
					// A reader that waits for GC before its open never enters it.
					Consistently(gate.opened, 100*time.Millisecond).ShouldNot(Receive())
					close(gate.release)
					Eventually(collected).Should(Receive(BeNil()))
					var res result
					Eventually(opened).Should(Receive(&res))
					r := MustOpen(res.r, res.err)
					read := make([]byte, len(data))
					MustSucceed(r.ReadAt(read, 0))
					Expect(read).To(Equal(data))
				})
			})

			Context("Happy path - one file", func() {
				It("Should garbage collect one tombstone", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        9 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
					)
					MustSucceed(db.Delete(
						ctx,
						telem.TimeRange{
							Start: 12*telem.SecondTS + 1,
							End:   16*telem.SecondTS + 1,
						},
						fixedOffset(3),
						fixedOffset(7),
					))

					By("Garbage collecting and asserting the file got smaller")
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(10)))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(6)))

					By("Asserting that we can still write to the file")
					writeDomain(
						ctx,
						db,
						(20 * telem.SecondTS).Range(28*telem.SecondTS+1),
						[]byte{20, 21, 22, 23, 24, 25, 26, 27, 28},
					)

					By("Asserting that the data is correct")
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(
						i.TimeRange(),
					).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
					r := MustSucceed(i.OpenReader(ctx))
					buf := make([]byte, 3)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{10, 11, 12}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					Expect(
						i.TimeRange(),
					).To(Equal((16*telem.SecondTS + 1).Range(19*telem.SecondTS + 1)))
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 3)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{17, 18, 19}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeTrue())
					Expect(
						i.TimeRange(),
					).To(Equal((20 * telem.SecondTS).Range(28*telem.SecondTS + 1)))
					r = MustSucceed(i.OpenReader(ctx))
					buf = make([]byte, 9)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{20, 21, 22, 23, 24, 25, 26, 27, 28}))
					Expect(r.Close()).To(Succeed())

					Expect(i.Next()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It("Should garbage collect multiple tombstones", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        20 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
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
						(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
						[]byte{30, 31, 32, 33, 34, 35, 36},
					)
					MustSucceed(db.Delete(
						ctx,
						telem.TimeRange{
							Start: 12*telem.SecondTS + 1,
							End:   33*telem.SecondTS + 1,
						},
						fixedOffset(3),
						fixedOffset(4),
					))

					By("Garbage collecting and asserting the file got smaller")
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(21)))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(6)))

					By("Asserting that we can still write to the file")
					// Opening two writers to force the first one to go to the empty
					// 2.domain. This way, the second one can go to 1.domain.
					w1 := MustSucceed(
						db.OpenWriter(
							ctx,
							domain.WriterConfig{Start: 50 * telem.SecondTS},
						),
					)
					w2 := MustSucceed(
						db.OpenWriter(
							ctx,
							domain.WriterConfig{Start: 50 * telem.SecondTS},
						),
					)
					MustSucceed(w2.Write([]byte{50, 51, 52}))
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(9)))
					Expect(
						w2.CommitPrefix(ctx, 52*telem.SecondTS+1, w2.Len(), nil),
					).To(Succeed())
					Expect(w2.Close()).To(Succeed())
					Expect(w1.Close()).To(Succeed())

					By("Asserting that we can still delete data")
					MustSucceed(db.Delete(
						ctx,
						(11 * telem.SecondTS).Range(35*telem.SecondTS),
						fixedOffset(2),
						fixedOffset(1),
					))

					By("Asserting that the data did not change", func() {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((10 * telem.SecondTS).Range(11 * telem.SecondTS)))
						r := MustSucceed(i.OpenReader(ctx))
						buf := make([]byte, 1)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{10}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((35 * telem.SecondTS).Range(36*telem.SecondTS + 1)))
						r = MustSucceed(i.OpenReader(ctx))
						buf = make([]byte, 2)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{35, 36}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((50 * telem.SecondTS).Range(52*telem.SecondTS + 1)))
						r = MustSucceed(i.OpenReader(ctx))
						buf = make([]byte, 3)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{50, 51, 52}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					})
				})

				It(
					"Should garbage collect multiple tombstones based on the threshold",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        (1.25 * 20) * telem.Byte,
							GCThreshold:     float32(16) / 20,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
							[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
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
							(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36},
						)
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 12*telem.SecondTS + 1,
								End:   33*telem.SecondTS + 1,
							},
							fixedOffset(3),
							fixedOffset(4),
						))

						By(
							"Garbage collecting and asserting the file did not get smaller as the threshold is not reached.",
						)
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(21)))
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(21)))

						By("Deleting more data to reach the threshold")
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 10*telem.SecondTS + 1,
								End:   12*telem.SecondTS + 1,
							},
							fixedOffset(1),
							fixedOffset(3),
						))
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(4)))

						By("Asserting that the data did not change", func() {
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((10 * telem.SecondTS).Range(10*telem.SecondTS + 1)))
							r := MustSucceed(i.OpenReader(ctx))
							buf := make([]byte, 1)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{10}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((33*telem.SecondTS + 1).Range(36*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 3)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{34, 35, 36}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeFalse())
							Expect(i.Close()).To(Succeed())
						})
					},
				)

				It(
					"Should not garbage collect a file that is oversize but not still being written to",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        13 * telem.Byte,
							GCThreshold:     math.SmallestNonzeroFloat32,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(1 * telem.SecondTS).Range(7*telem.SecondTS+1),
							[]byte{1, 2, 3, 4, 5, 6, 7},
						)
						MustSucceed(db.Delete(
							ctx,
							(1 * telem.SecondTS).Range(3*telem.SecondTS),
							fixedOffset(0),
							fixedOffset(2),
						))
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								domain.WriterConfig{Start: 10 * telem.SecondTS},
							),
						)

						MustSucceed(w.Write([]byte{10, 11, 12, 13, 14}))

						// Now, file 1 should be oversize
						Expect(db.GarbageCollect(ctx)).To(Succeed())

						By("Expecting that garbage collection did not occur")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(12)))

						By(
							"Closing the writer and expecting garbage collection to occur",
						)
						Expect(
							w.CommitPrefix(ctx, 14*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())

						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))

						By("Asserting that the data did not change", func() {
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((3 * telem.SecondTS).Range(7*telem.SecondTS + 1)))
							r := MustSucceed(i.OpenReader(ctx))
							buf := make([]byte, 5)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{3, 4, 5, 6, 7}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((10 * telem.SecondTS).Range(14*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 5)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{10, 11, 12, 13, 14}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeFalse())
							Expect(i.Close()).To(Succeed())
						})
					},
				)

				It(
					"Should not garbage collect a file that has an open reader on it",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        9 * telem.Byte,
							GCThreshold:     math.SmallestNonzeroFloat32,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
							[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
						)
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 12*telem.SecondTS + 1,
								End:   16*telem.SecondTS + 1,
							},
							fixedOffset(3),
							fixedOffset(7),
						))

						iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						r := MustSucceed(iter.OpenReader(ctx))

						By("Garbage collecting and asserting the file did not change")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(r.Close()).To(Succeed())
						Expect(iter.Close()).To(Succeed())

						By("Asserting that we can still write to the file")
						writeDomain(
							ctx,
							db,
							(20 * telem.SecondTS).Range(28*telem.SecondTS+1),
							[]byte{20, 21, 22, 23, 24, 25, 26, 27, 28},
						)

						By("Asserting that the data is correct")
						data := MustSucceed(
							testutil.ReadDomain(
								ctx,
								db,
								(20 * telem.SecondTS).Range(29*telem.SecondTS+1),
							),
						)
						Expect(data).To(HaveLen(9))
						Expect(
							data,
						).To(Equal([]byte{20, 21, 22, 23, 24, 25, 26, 27, 28}))

						By("Garbage collecting and asserting the file did not change")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(6)))

						Expect(db.Close()).To(Succeed())
					},
				)
			})

			Context("Happy path - multiple files", func() {
				It("Should garbage collect multiple tombstones", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						MaxDescriptors:  4,
						FileSize:        2 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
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
						(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
						[]byte{30, 31, 32, 33, 34, 35, 36},
					)
					MustSucceed(db.Delete(
						ctx,
						telem.TimeRange{
							Start: 12*telem.SecondTS + 1,
							End:   33*telem.SecondTS + 1,
						},
						fixedOffset(3),
						fixedOffset(4),
					))

					By("Garbage collecting and asserting the file got smaller")
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(10)))
					Expect(MustSucceed(fs.Stat("2.domain")).Size()).To(Equal(int64(4)))
					Expect(MustSucceed(fs.Stat("3.domain")).Size()).To(Equal(int64(7)))

					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(3)))
					Expect(MustSucceed(fs.Stat("2.domain")).Size()).To(Equal(int64(0)))
					Expect(MustSucceed(fs.Stat("3.domain")).Size()).To(Equal(int64(3)))

					writeDomain(
						ctx,
						db,
						(100 * telem.SecondTS).Range(105*telem.SecondTS+1),
						[]byte{100, 101, 102, 103, 104, 105},
					)
					writeDomain(
						ctx,
						db,
						(110 * telem.SecondTS).Range(115*telem.SecondTS+1),
						[]byte{110, 111, 112, 113, 114, 115},
					)

					By("Asserting that the data did not change", func() {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
						r := MustSucceed(i.OpenReader(ctx))
						buf := make([]byte, 3)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{10, 11, 12}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((33*telem.SecondTS + 1).Range(36*telem.SecondTS + 1)))
						r = MustSucceed(i.OpenReader(ctx))
						buf = make([]byte, 3)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{34, 35, 36}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((100 * telem.SecondTS).Range(105*telem.SecondTS + 1)))
						r = MustSucceed(i.OpenReader(ctx))
						buf = make([]byte, 6)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{100, 101, 102, 103, 104, 105}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((110 * telem.SecondTS).Range(115*telem.SecondTS + 1)))
						r = MustSucceed(i.OpenReader(ctx))
						buf = make([]byte, 6)
						MustSucceed(r.ReadAt(buf, 0))
						Expect(buf).To(Equal([]byte{110, 111, 112, 113, 114, 115}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					})
				})

				It(
					"Should garbage collect multiple tombstones across many files",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        7 * telem.Byte,
							GCThreshold:     math.SmallestNonzeroFloat32,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
							[]byte{10, 11, 12, 13},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(20 * telem.SecondTS).Range(25*telem.SecondTS+1),
							[]byte{20, 21, 22, 23, 24, 25},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36},
						)
						// file 2
						writeDomain(
							ctx,
							db,
							(40 * telem.SecondTS).Range(43*telem.SecondTS+1),
							[]byte{40, 41, 43},
						)
						// file 3
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 23 * telem.SecondTS,
								End:   41 * telem.SecondTS,
							},
							fixedOffset(3),
							fixedOffset(1),
						))

						By("Garbage collecting and asserting the files got smaller")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(7)))
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(3)))

						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(7)))
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(0)))
						// File 3 should not get smaller since it is not full.
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(3)))

						By("Asserting that we can still write data")
						writeDomain(
							ctx,
							db,
							(44 * telem.SecondTS).Range(44*telem.SecondTS+1),
							[]byte{44},
						)
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(4)))

						By("Asserting that the data did not change", func() {
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((20 * telem.SecondTS).Range(23 * telem.SecondTS)))
							r := MustSucceed(i.OpenReader(ctx))
							buf := make([]byte, 3)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{20, 21, 22}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((41 * telem.SecondTS).Range(43*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 2)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{41, 43}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((44 * telem.SecondTS).Range(44*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 1)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{44}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeFalse())
							Expect(i.Close()).To(Succeed())
						})
					},
				)

				It(
					"Should garbage collect tombstones based on the threshold",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        7 * telem.Byte,
							GCThreshold:     0.4,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
							[]byte{10, 11, 12, 13},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(20 * telem.SecondTS).Range(25*telem.SecondTS+1),
							[]byte{20, 21, 22, 23, 24, 25},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36},
						)
						// file 2
						writeDomain(
							ctx,
							db,
							(40 * telem.SecondTS).Range(43*telem.SecondTS+1),
							[]byte{40, 41, 43},
						)
						// file 3
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 23 * telem.SecondTS,
								End:   41 * telem.SecondTS,
							},
							fixedOffset(3),
							fixedOffset(1),
						))

						By("Garbage collecting and asserting the file got smaller")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(7)))
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(3)))

						Expect(db.GarbageCollect(ctx)).To(Succeed())
						// file 1 should be collected (3 > 2)
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(7)))
						// file 2 should be collected (7 > 2)
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(0)))
						// file 3 should not be garbage collected (1 < 2)
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(3)))

						By("Asserting that the data did not change", func() {
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((20 * telem.SecondTS).Range(23 * telem.SecondTS)))
							r := MustSucceed(i.OpenReader(ctx))
							buf := make([]byte, 3)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{20, 21, 22}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((41 * telem.SecondTS).Range(43*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 2)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{41, 43}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeFalse())
							Expect(i.Close()).To(Succeed())
						})
					},
				)
			})

			Context("Tombstone persist", func() {
				It(
					"Should preserve the tombstones after database closure",
					func(ctx SpecContext) {
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        7 * telem.Byte,
							GCThreshold:     0.4,
							Instrumentation: PanicLogger(),
						}))
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
							[]byte{10, 11, 12, 13},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(20 * telem.SecondTS).Range(25*telem.SecondTS+1),
							[]byte{20, 21, 22, 23, 24, 25},
						)
						// file 1
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36},
						)
						// file 2
						writeDomain(
							ctx,
							db,
							(40 * telem.SecondTS).Range(46*telem.SecondTS+1),
							[]byte{40, 41, 43, 44, 45, 46},
						)
						// file 3
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 23 * telem.SecondTS,
								End:   41 * telem.SecondTS,
							},
							fixedOffset(3),
							fixedOffset(1),
						))

						By("Reopening the DB")
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              fs,
							FileSize:        7 * telem.Byte,
							GCThreshold:     0.4,
							Instrumentation: PanicLogger(),
						}))

						By("Garbage collecting and asserting the file got smaller")
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(10)))
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(7)))
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(6)))

						Expect(db.GarbageCollect(ctx)).To(Succeed())
						// file 1 should be collected (3 > 2)
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(7)))
						// file 2 should be collected (7 > 2)
						Expect(
							MustSucceed(fs.Stat("2.domain")).Size(),
						).To(Equal(int64(0)))
						// file 3 should not be garbage collected (1 < 2)
						Expect(
							MustSucceed(fs.Stat("3.domain")).Size(),
						).To(Equal(int64(6)))

						By("Asserting that new data would still be written")
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(35*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35},
						)

						// It's difficult to test that the new data actually went to a
						// specific freed file – as they could go to any one of file 1,
						// 2, 4 since they are all below the file size limit.

						By("Asserting that the data did not change", func() {
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((20 * telem.SecondTS).Range(23 * telem.SecondTS)))
							r := MustSucceed(i.OpenReader(ctx))
							buf := make([]byte, 3)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{20, 21, 22}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((30 * telem.SecondTS).Range(35*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 6)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{30, 31, 32, 33, 34, 35}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((41 * telem.SecondTS).Range(46*telem.SecondTS + 1)))
							r = MustSucceed(i.OpenReader(ctx))
							buf = make([]byte, 5)
							MustSucceed(r.ReadAt(buf, 0))
							Expect(buf).To(Equal([]byte{41, 43, 44, 45, 46}))
							Expect(r.Close()).To(Succeed())

							Expect(i.Next()).To(BeFalse())
							Expect(i.Close()).To(Succeed())
						})
					},
				)
			})

			Context("Uncommitted writes", func() {
				BeforeEach(func() {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        4 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
				})

				It("Should reclaim the bytes of a writer that never commits", func(
					ctx SpecContext,
				) {
					w := MustSucceed(db.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 10 * telem.SecondTS},
					))
					MustSucceed(w.Write([]byte{10, 11, 12, 13}))
					Expect(w.Close()).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(4)))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(0)))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It("Should reclaim the bytes written after the last commit", func(
					ctx SpecContext,
				) {
					w := MustSucceed(db.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 10 * telem.SecondTS},
					))
					MustSucceed(w.Write([]byte{10, 11, 12}))
					Expect(
						w.CommitPrefix(ctx, 12*telem.SecondTS+1, w.Len(), nil),
					).To(Succeed())
					MustSucceed(w.Write([]byte{13, 14, 15, 16}))
					Expect(w.Close()).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(7)))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(3)))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(
						i.TimeRange(),
					).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
					r := MustSucceed(i.OpenReader(ctx))
					buf := make([]byte, 3)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{10, 11, 12}))
					Expect(r.Close()).To(Succeed())
					Expect(i.Next()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It("Should reclaim the bytes only once the file is full", func(
					ctx SpecContext,
				) {
					w := MustSucceed(db.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 10 * telem.SecondTS},
					))
					MustSucceed(w.Write([]byte{10, 11}))
					Expect(w.Close()).To(Succeed())
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(2)))
					writeDomain(
						ctx,
						db,
						(20 * telem.SecondTS).Range(21*telem.SecondTS+1),
						[]byte{20, 21},
					)
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(4)))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(MustSucceed(fs.Stat("1.domain")).Size()).To(Equal(int64(2)))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					r := MustSucceed(i.OpenReader(ctx))
					buf := make([]byte, 2)
					MustSucceed(r.ReadAt(buf, 0))
					Expect(buf).To(Equal([]byte{20, 21}))
					Expect(r.Close()).To(Succeed())
					Expect(i.Next()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})
			})

			Context("Regression", func() {
				// GC must leave no reader on the old file, which would read incorrect
				// data.
				Specify("Reader should be recycled", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        7 * telem.Byte,
						GCThreshold:     0,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13},
					)
					// file 1
					writeDomain(
						ctx,
						db,
						(20 * telem.SecondTS).Range(25*telem.SecondTS+1),
						[]byte{20, 21, 22, 23, 24, 25},
					)
					// file 1
					writeDomain(
						ctx,
						db,
						(30 * telem.SecondTS).Range(36*telem.SecondTS+1),
						[]byte{30, 31, 32, 33, 34, 35, 36},
					)
					// file 2
					writeDomain(
						ctx,
						db,
						(40 * telem.SecondTS).Range(46*telem.SecondTS+1),
						[]byte{40, 41, 43, 44, 45, 46},
					)
					// file 3
					i := db.OpenIterator(
						domain.IteratorConfig{Bounds: telem.TimeRangeMax},
					)
					Expect(i.SeekLE(ctx, 43*telem.SecondTS)).To(BeTrue())
					r := MustSucceed(i.OpenReader(ctx))
					Expect(r.Close()).To(Succeed())

					MustSucceed(db.Delete(
						ctx,
						telem.TimeRange{
							Start: 23 * telem.SecondTS,
							End:   41 * telem.SecondTS,
						},
						fixedOffset(3),
						fixedOffset(1),
					))
					Expect(db.GarbageCollect(ctx)).To(Succeed())

					Expect(i.SeekLE(ctx, 43*telem.SecondTS)).To(BeTrue())
					r = MustSucceed(i.OpenReader(ctx))
					b := make([]byte, 2)
					MustSucceed(r.ReadAt(b, 0))
					Expect(b).To(Equal([]byte{41, 43}))
					Expect(r.Close()).To(Succeed())
					Expect(i.Close()).To(Succeed())
				})

				// gcReaders must not pop the reader slice while it iterates it.
				Specify("Reader gc", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        7 * telem.Byte,
						GCThreshold:     0,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13},
					)
					// file 1
					i := db.OpenIterator(
						domain.IteratorConfig{Bounds: telem.TimeRangeMax},
					)
					Expect(i.SeekLE(ctx, 43*telem.SecondTS)).To(BeTrue())
					r1 := MustSucceed(i.OpenReader(ctx))
					r2 := MustSucceed(i.OpenReader(ctx))
					Expect(r1.Close()).To(Succeed())
					Expect(r2.Close()).To(Succeed())

					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(i.Close()).To(Succeed())
					Expect(db.Close()).To(Succeed())
				})
			})

			Context("Close", func() {
				It("Should not allow GC on a closed DB", func(ctx SpecContext) {
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        20 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					Expect(db.Close()).To(Succeed())
					Expect(db.GarbageCollect(ctx)).To(MatchError(domain.ErrDBClosed))
				})
			})

			Context("Faulty file system", func() {
				var faulty *FaultyFS
				BeforeEach(func(ctx SpecContext) {
					faulty = WrapFaultyFS(fs)
					db = MustOpen(domain.Open(domain.Config{
						FS:              faulty,
						FileSize:        9 * telem.Byte,
						GCThreshold:     math.SmallestNonzeroFloat32,
						Instrumentation: PanicLogger(),
					}))
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
						[]byte{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
					)
					MustSucceed(db.Delete(
						ctx,
						telem.TimeRange{
							Start: 12*telem.SecondTS + 1,
							End:   16*telem.SecondTS + 1,
						},
						fixedOffset(3),
						fixedOffset(7),
					))
				})

				// A rewrite that keeps its handles open blocks every later rename of
				// the file on Windows, which stops collection for good.
				DescribeTable(
					"Should keep no handles when the rewrite fails",
					func(ctx SpecContext, fail FaultyFSOption) {
						faulty.SetOptions(fail)
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						open := faulty.OpenFiles()
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						Expect(faulty.OpenFiles()).To(Equal(open))

						By("Collecting once the fault clears")
						faulty.SetOptions()
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(6)))
					},
					Entry("reading the live data", WithFailReadAt("1.domain")),
					Entry("writing the copy", WithFailWrite("1.domain_gc")),
				)

				It("Should keep the data readable when the copy fails to rename",
					func(ctx SpecContext) {
						faulty.SetOptions(WithFailRename("1.domain_gc"))
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						faulty.SetOptions()
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{10, 11, 12, 17, 18, 19}))
					})

				It("Should not keep stale bytes from a copy that failed to rename",
					func(ctx SpecContext) {
						faulty.SetOptions(WithFailRename("1.domain_gc"))
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						faulty.SetOptions()
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 10*telem.SecondTS + 1,
								End:   12*telem.SecondTS + 1,
							},
							fixedOffset(1),
							fixedOffset(3),
						))
						Expect(db.GarbageCollect(ctx)).To(Succeed())
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(4)))
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{10, 17, 18, 19}))
					})

				It("Should surface a failed rename", func(ctx SpecContext) {
					faulty.SetOptions(WithFailRename("1.domain"))
					Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
				})

				DescribeTable(
					"Should persist the offsets of a file compacted before a failure",
					func(ctx SpecContext, fail FaultyFSOption) {
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(39*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36, 37, 38, 39},
						)
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 32*telem.SecondTS + 1,
								End:   36*telem.SecondTS + 1,
							},
							fixedOffset(3),
							fixedOffset(7),
						))
						faulty.SetOptions(fail)
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						faulty.SetOptions()
						Expect(
							MustSucceed(fs.Stat("1.domain")).Size(),
						).To(Equal(int64(6)))
						writeDomain(
							ctx,
							db,
							(50 * telem.SecondTS).Range(52*telem.SecondTS+1),
							[]byte{50, 51, 52},
						)

						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              faulty,
							FileSize:        9 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{
							10, 11, 12, 17, 18, 19,
							30, 31, 32, 37, 38, 39,
							50, 51, 52,
						}))
					},
					Entry("writing the copy", WithFailWrite("2.domain_gc")),
					Entry("renaming the file", WithFailRename("2.domain")),
				)

				It(
					"Should keep the offsets of a collection whose index write failed "+
						"once the DB closes",
					func(ctx SpecContext) {
						faulty.SetOptions(WithFailWrite("index.domain.tmp"))
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						faulty.SetOptions()
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              faulty,
							FileSize:        9 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{10, 11, 12, 17, 18, 19}))
					},
				)

				DescribeTable(
					"Should keep the offsets of a collection that failed after a swap "+
						"once the DB closes",
					func(ctx SpecContext, fail FaultyFSOption) {
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(39*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36, 37, 38, 39},
						)
						MustSucceed(db.Delete(
							ctx,
							telem.TimeRange{
								Start: 32*telem.SecondTS + 1,
								End:   36*telem.SecondTS + 1,
							},
							fixedOffset(3),
							fixedOffset(7),
						))
						faulty.SetOptions(fail)
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						faulty.SetOptions()
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              faulty,
							FileSize:        9 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{
							10, 11, 12, 17, 18, 19,
							30, 31, 32, 37, 38, 39,
						}))
					},
					Entry("writing the copy", WithFailWrite("2.domain_gc")),
					Entry("renaming the file", WithFailRename("2.domain")),
				)

				It(
					"Should keep a deleted range gone when its index write failed "+
						"once the DB closes",
					func(ctx SpecContext) {
						writeDomain(
							ctx,
							db,
							(30 * telem.SecondTS).Range(39*telem.SecondTS+1),
							[]byte{30, 31, 32, 33, 34, 35, 36, 37, 38, 39},
						)
						writeDomain(
							ctx,
							db,
							(50 * telem.SecondTS).Range(52*telem.SecondTS+1),
							[]byte{50, 51, 52},
						)
						faulty.SetOptions(
							WithFailWrite("index.domain", "index.domain.tmp"),
						)
						deleted := (30 * telem.SecondTS).Range(39*telem.SecondTS + 1)
						changes, err := db.Delete(
							ctx,
							deleted,
							fixedOffset(0),
							fixedOffset(10),
						)
						Expect(err).To(MatchError(ErrFault))
						Expect(changes).To(Equal([]telem.TimeRange{deleted}))
						faulty.SetOptions()
						Expect(db.Close()).To(Succeed())
						db = MustOpen(domain.Open(domain.Config{
							FS:              faulty,
							FileSize:        9 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						Expect(
							testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
						).To(Equal([]byte{10, 11, 12, 17, 18, 19, 50, 51, 52}))
					},
				)

				It("Should return the error of a failed repair from Close",
					func(ctx SpecContext) {
						faulty.SetOptions(WithFailWrite("index.domain.tmp"))
						Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
						Expect(db.Close()).To(MatchError(ErrFault))
						faulty.SetOptions()
						Expect(faulty.OpenFiles()).To(BeZero())
					})

				It("Should surface a failed rejuvenation", func(ctx SpecContext) {
					faulty.SetOptions(
						WithFailStat("1.domain"),
						WithFailAfter(FaultOpRename),
					)
					Expect(db.GarbageCollect(ctx)).To(MatchError(ErrFault))
				})
			})
		})
	}
	It("Should collect a DB with the maximum file key", func(ctx SpecContext) {
		memFS := fs.NewMem()
		createCounter(memFS, math.MaxUint16)
		for key := 1; key <= math.MaxUint16; key++ {
			f := MustSucceed(memFS.Open(
				strconv.Itoa(key)+".domain",
				os.O_CREATE|os.O_RDWR,
			))
			Expect(f.Close()).To(Succeed())
		}
		db := MustOpen(domain.Open(domain.Config{
			FS:              memFS,
			Instrumentation: PanicLogger(),
		}))
		Expect(db.GarbageCollect(ctx)).To(Succeed())
	})
	It(
		"Should collect a DB whose counter names keys with no file",
		func(ctx SpecContext) {
			memFS := fs.NewMem()
			createCounter(memFS, 3)
			db := MustOpen(domain.Open(domain.Config{
				FS:              memFS,
				FileSize:        4 * telem.Byte,
				GCThreshold:     math.SmallestNonzeroFloat32,
				Instrumentation: PanicLogger(),
			}))
			tr := (10 * telem.SecondTS).Range(14 * telem.SecondTS)
			writeDomain(ctx, db, tr, []byte{1, 2, 3, 4})
			MustSucceed(db.Delete(ctx, tr, fixedOffset(0), fixedOffset(4)))
			Expect(db.GarbageCollect(ctx)).To(Succeed())
			Expect(MustSucceed(memFS.Stat("4.domain")).Size()).To(BeZero())
			Expect(db.Close()).To(Succeed())
		},
	)
})
