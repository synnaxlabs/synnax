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
	"encoding/binary"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DB", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			Describe("HasDataFor", func() {
				var (
					db *domain.DB
					fs fs.FS
				)
				BeforeEach(func() {
					fs = openFS()
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
				})

				It(
					"Should return true if the domain DB has data for particular time range",
					func(ctx SpecContext) {
						tr := (10 * telem.SecondTS).SpanRange(10 * telem.Second)
						Expect(
							testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3, 4, 5, 6}),
						).To(Succeed())
						Expect(db.HasDataFor(ctx, tr)).To(BeTrue())
					},
				)

				It(
					"Should return false if the domain DB does not have data for particular time range",
					func(ctx SpecContext) {
						tr := (10 * telem.SecondTS).SpanRange(10 * telem.Second)
						Expect(
							testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3, 4, 5, 6}),
						).To(Succeed())
						Expect(
							db.HasDataFor(
								ctx,
								(20 * telem.SecondTS).SpanRange(10*telem.Second),
							),
						).To(BeFalse())
					},
				)

				It("Should return false if the DB is empty", func(ctx SpecContext) {
					tr := (10 * telem.SecondTS).SpanRange(10 * telem.Second)
					Expect(db.HasDataFor(ctx, tr)).To(BeFalse())
				})
			})

			Describe("Close", func() {
				It(
					"Should return an error if there are open writers on the DB",
					func(ctx SpecContext) {
						fs := openFS()
						db := MustSucceed(domain.Open(domain.Config{
							FS:              fs,
							Instrumentation: PanicLogger(),
						}))
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						Expect(db.Close()).To(MatchError(resource.ErrOpen))
						Expect(w.Close()).To(Succeed())
						Expect(db.Close()).To(Succeed())
					},
				)
			})

			Describe("MarkClosed", func() {
				var db *domain.DB
				BeforeEach(func() {
					db = MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						Instrumentation: PanicLogger(),
					}))
				})

				It("Should refuse new writers", func(ctx SpecContext) {
					Expect(db.MarkClosed()).To(Succeed())
					Expect(
						db.OpenWriter(ctx, domain.WriterConfig{}),
					).Error().To(MatchError(domain.ErrDBClosed))
					Expect(db.Release()).To(Succeed())
				})

				It(
					"Should leave the DB open if a writer is open",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						Expect(db.MarkClosed()).To(MatchError(resource.ErrOpen))
						Expect(w.Close()).To(Succeed())
						w = MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						Expect(w.Close()).To(Succeed())
					},
				)

				It("Should return ErrDBClosed if the DB is closed", func() {
					Expect(db.MarkClosed()).To(Succeed())
					Expect(db.MarkClosed()).To(MatchError(domain.ErrDBClosed))
					Expect(db.Release()).To(Succeed())
				})
			})

			Describe("Retain", func() {
				It("Should leave the DB open until the release", func() {
					db := MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						Instrumentation: PanicLogger(),
					}))
					release := db.Retain()
					Expect(db.MarkClosed()).To(MatchError(resource.ErrOpen))
					release()
					Expect(db.MarkClosed()).To(Succeed())
					Expect(db.Release()).To(Succeed())
				})
			})

			Describe("Pin", func() {
				It("Should leave the DB open until the unpin", func() {
					db := MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						Instrumentation: PanicLogger(),
					}))
					unpin := db.Pin()
					Expect(db.MarkClosed()).To(MatchError(resource.ErrOpen))
					unpin()
					Expect(db.MarkClosed()).To(Succeed())
					Expect(db.Release()).To(Succeed())
				})
			})

			Describe("Holds", func() {
				It("Should count writers and pins, not retains", func(ctx SpecContext) {
					db := MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						Instrumentation: PanicLogger(),
					}))
					release := db.Retain()
					Expect(db.Holds()).To(BeZero())
					unpin := db.Pin()
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
					Expect(db.Holds()).To(BeEquivalentTo(2))
					Expect(w.Close()).To(Succeed())
					unpin()
					release()
					Expect(db.Holds()).To(BeZero())
				})
			})

			Describe("Drop", func() {
				var (
					db    *domain.DB
					freed bool
					free  func()
				)
				BeforeEach(func() {
					db = MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						Instrumentation: PanicLogger(),
					}))
					freed = false
					free = func() { freed = true }
				})
				It("Should free the DB in the call when nothing pins it", func() {
					db.Drop(free)
					Expect(freed).To(BeTrue())
				})
				It(
					"Should refuse new writers and hold the free until the last "+
						"writer closes",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						db.Drop(free)
						Expect(freed).To(BeFalse())
						Expect(db.OpenWriter(ctx, domain.WriterConfig{})).Error().
							To(MatchError(domain.ErrDBClosed))
						Expect(w.Close()).To(Succeed())
						Expect(freed).To(BeTrue())
					},
				)
				It("Should hold the free until the last retain releases", func() {
					release := db.Retain()
					db.Drop(free)
					Expect(freed).To(BeFalse())
					release()
					Expect(freed).To(BeTrue())
				})
			})

			Describe("Release", func() {
				It(
					"Should persist the data of a marked DB",
					func(ctx SpecContext) {
						fs := openFS()
						cfg := domain.Config{FS: fs, Instrumentation: PanicLogger()}
						db := MustSucceed(domain.Open(cfg))
						tr := (10 * telem.SecondTS).SpanRange(10 * telem.Second)
						Expect(
							testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3}),
						).To(Succeed())
						Expect(db.MarkClosed()).To(Succeed())
						Expect(db.Release()).To(Succeed())
						db = MustOpen(domain.Open(cfg))
						Expect(db.HasDataFor(ctx, tr)).To(BeTrue())
					},
				)
			})

			Describe("Size", func() {
				var (
					db *domain.DB
					fs fs.FS
				)
				BeforeEach(func() {
					fs = openFS()
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
				})

				It("Should return zero for an empty database", func() {
					Expect(db.Size()).To(Equal(telem.Size(0)))
				})

				It(
					"Should return the correct size after writing data",
					func(ctx SpecContext) {
						data := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
						tr := (10 * telem.SecondTS).SpanRange(10 * telem.Second)
						Expect(testutil.WriteDomain(ctx, db, tr, data)).To(Succeed())
						Expect(db.Size()).To(Equal(telem.Size(len(data))))
					},
				)

				It(
					"Should accumulate size across multiple writes",
					func(ctx SpecContext) {
						data1 := []byte{1, 2, 3, 4, 5}
						tr1 := (10 * telem.SecondTS).SpanRange(5 * telem.Second)
						Expect(testutil.WriteDomain(ctx, db, tr1, data1)).To(Succeed())

						data2 := []byte{6, 7, 8, 9, 10, 11, 12}
						tr2 := (20 * telem.SecondTS).SpanRange(7 * telem.Second)
						Expect(testutil.WriteDomain(ctx, db, tr2, data2)).To(Succeed())

						expectedSize := telem.Size(len(data1) + len(data2))
						Expect(db.Size()).To(Equal(expectedSize))
					},
				)
			})
		})
	}

	Describe("Open", func() {
		It("Should reject a file size that does not fit in 32 bits", func() {
			Expect(domain.Open(domain.Config{
				FS:              fs.NewMem(),
				Instrumentation: PanicLogger(),
				FileSize:        5 * telem.Gigabyte,
			})).Error().To(MatchError(ContainSubstring("file_size")))
		})
		Describe("Pointers that a write of the index left torn", func() {
			ranges := []telem.TimeRange{
				(10 * telem.SecondTS).SpanRange(telem.Second),
				(20 * telem.SecondTS).SpanRange(telem.Second),
			}
			open := func(fsys fs.FS) *domain.DB {
				GinkgoHelper()
				return MustSucceed(domain.Open(domain.Config{
					FS:              fsys,
					Instrumentation: PanicLogger(),
				}))
			}
			// walk returns the time range of each domain of a DB that opens on fsys. It
			// stops after one more domain than ranges holds.
			walk := func(ctx SpecContext, fsys fs.FS) []telem.TimeRange {
				GinkgoHelper()
				db := DeferClose(open(fsys))
				iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
				var read []telem.TimeRange
				for ok := iter.SeekFirst(ctx); ok && len(read) <= len(ranges); {
					read = append(read, iter.TimeRange())
					ok = iter.Next()
				}
				Expect(iter.Close()).To(Succeed())
				return read
			}
			It(
				"Should keep the pointers before a failed append",
				func(ctx SpecContext) {
					mem := fs.NewMem()
					hooked := &hookedFS{FS: mem}
					db := open(hooked)
					for _, tr := range ranges {
						Expect(testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3, 4})).
							To(Succeed())
					}
					// The append truncates the file to hold three pointers and then
					// fails, which leaves a pointer of zeros after the two.
					hooked.write = func([]byte) error { return ErrFault }
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(30 * telem.SecondTS).SpanRange(telem.Second),
						[]byte{1, 2, 3, 4},
					)).To(MatchError(ErrFault))
					Expect(walk(ctx, mem)).To(Equal(ranges))
					hooked.write = nil
					Expect(db.Close()).To(Succeed())
				},
			)
			It("Should pass the error handler the count of the pointers that it drops",
				func(ctx SpecContext) {
					mem := fs.NewMem()
					db := open(mem)
					for _, tr := range ranges {
						Expect(testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3, 4})).
							To(Succeed())
					}
					Expect(db.Close()).To(Succeed())
					b := MustSucceed(fs.ReadFile(mem, "index.domain"))
					torn := slices.Concat(b, make([]byte, 26))
					Expect(fs.WriteFile(mem, "index.domain", torn)).To(Succeed())
					errs := make(chan error, 2)
					db = MustSucceed(domain.Open(domain.Config{
						FS:              mem,
						Instrumentation: PanicLogger(),
						ErrorHandler:    func(err error) { errs <- err },
					}))
					Expect(errs).To(Receive(SatisfyAll(
						Satisfy(func(err error) bool {
							return errors.Is(err, domain.ErrTorn)
						}),
						MatchError(ContainSubstring("dropped 1 of 3 domain pointers")),
					)))
					Expect(errs).ToNot(Receive())
					Expect(db.Close()).To(Succeed())
				})
			// pointer encodes a pointer over tr to size bytes at offset of data file 1.
			pointer := func(tr telem.TimeRange, offset, size uint32) []byte {
				b := make([]byte, 26)
				binary.LittleEndian.PutUint64(b[:8], uint64(tr.Start))
				binary.LittleEndian.PutUint64(b[8:16], uint64(tr.End))
				binary.LittleEndian.PutUint16(b[16:18], 1)
				binary.LittleEndian.PutUint32(b[18:22], offset)
				binary.LittleEndian.PutUint32(b[22:26], size)
				return b
			}
			DescribeTable(
				"Should drop a pointer that no write left whole",
				func(ctx SpecContext, torn []byte, keepsLater bool) {
					mem := fs.NewMem()
					all := append(
						slices.Clone(ranges),
						(40 * telem.SecondTS).SpanRange(telem.Second),
					)
					db := open(mem)
					for _, tr := range all {
						Expect(testutil.WriteDomain(ctx, db, tr, []byte{1, 2, 3, 4})).
							To(Succeed())
					}
					Expect(db.Close()).To(Succeed())
					// Each domain holds four bytes of data file 1, so the second one
					// starts at offset 4.
					b := MustSucceed(fs.ReadFile(mem, "index.domain"))
					file := slices.Concat(b[:52], torn, b[52:])
					Expect(fs.WriteFile(mem, "index.domain", file)).To(Succeed())
					want := ranges
					if keepsLater {
						want = all
					}
					Expect(walk(ctx, mem)).To(Equal(want))
				},
				Entry(
					"and keep the later ones, for a copy of the one before it",
					pointer((20*telem.SecondTS).SpanRange(telem.Second), 4, 4),
					true,
				),
				Entry(
					"and keep the later ones, for one over the same data",
					pointer((30*telem.SecondTS).SpanRange(telem.Second), 4, 4),
					true,
				),
				Entry(
					"and keep the later ones, for one that overlaps the one before it",
					pointer((20500*telem.MillisecondTS).SpanRange(telem.Second), 12, 4),
					true,
				),
				Entry(
					"and the later ones, for one that holds no bytes",
					pointer((30*telem.SecondTS).SpanRange(telem.Second), 12, 0),
					false,
				),
				Entry(
					"and keep the later ones, for one that ends before it starts",
					pointer((31*telem.SecondTS).Range(30*telem.SecondTS), 12, 4),
					true,
				),
			)
		})
	})

	Describe("Attempting Operations on a Closed DB", func() {
		Describe("HasDataFor", func() {
			It("Should return ErrDBClosed", func(ctx SpecContext) {
				db := MustSucceed(domain.Open(domain.Config{
					FS:              fs.NewMem(),
					Instrumentation: PanicLogger(),
				}))
				Expect(db.Close()).To(Succeed())
				Expect(
					db.HasDataFor(ctx, telem.TimeRange{}),
				).Error().
					To(MatchError(domain.ErrDBClosed))
			})
		})
	})
})
