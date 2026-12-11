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
	"sync"
	"sync/atomic"
	"testing"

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

var _ = Describe("Iterator Behavior", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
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
			Describe("Commits during iteration", func() {
				var (
					first  = (20 * telem.SecondTS).SpanRange(10 * telem.Second)
					second = (40 * telem.SecondTS).SpanRange(10 * telem.Second)
					early  = (10 * telem.SecondTS).SpanRange(5 * telem.Second)
				)
				BeforeEach(func(ctx SpecContext) {
					writeDomain(ctx, db, first, []byte{1, 2})
					writeDomain(ctx, db, second, []byte{2})
				})

				It("Should move to the next domain after an earlier insert", func(
					ctx SpecContext,
				) {
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					writeDomain(ctx, db, early, []byte{3})
					Expect(i.Next()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(second))
					Expect(i.Close()).To(Succeed())
				})

				It("Should move to the previous domain after an earlier insert", func(
					ctx SpecContext,
				) {
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, second.Start)).To(BeTrue())
					writeDomain(ctx, db, early, []byte{3})
					Expect(i.Prev()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(first))
					Expect(i.Close()).To(Succeed())
				})

				DescribeTable(
					"Should step again after a step that found no domain, once a "+
						"domain is written past its domain",
					func(
						ctx SpecContext,
						seek telem.TimeStamp,
						step func(*domain.Iterator) bool,
						written telem.TimeRange,
					) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekGE(ctx, seek)).To(BeTrue())
						Expect(step(i)).To(BeFalse())
						Expect(i.Valid()).To(BeFalse())
						writeDomain(ctx, db, written, []byte{3})
						Expect(step(i)).To(BeTrue())
						Expect(i.Valid()).To(BeTrue())
						Expect(i.TimeRange()).To(Equal(written))
						Expect(i.Close()).To(Succeed())
					},
					Entry(
						"on Next",
						second.Start,
						(*domain.Iterator).Next,
						(60*telem.SecondTS).SpanRange(5*telem.Second),
					),
					Entry("on Prev", first.Start, (*domain.Iterator).Prev, early),
				)

				DescribeTable(
					"Should turn from its domain after a step that found no domain",
					func(
						ctx SpecContext,
						seek telem.TimeStamp,
						step, turn func(*domain.Iterator) bool,
						want telem.TimeRange,
					) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekGE(ctx, seek)).To(BeTrue())
						Expect(step(i)).To(BeFalse())
						Expect(turn(i)).To(BeTrue())
						Expect(i.TimeRange()).To(Equal(want))
						Expect(i.Close()).To(Succeed())
					},
					Entry(
						"from Next to Prev",
						second.Start,
						(*domain.Iterator).Next,
						(*domain.Iterator).Prev,
						first,
					),
					Entry(
						"from Prev to Next",
						first.Start,
						(*domain.Iterator).Prev,
						(*domain.Iterator).Next,
						second,
					),
				)

				DescribeTable(
					"Should not step until a seek",
					func(ctx SpecContext, unplace func(SpecContext, *domain.Iterator)) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
						unplace(ctx, i)
						Expect(i.Next()).To(BeFalse())
						Expect(i.Prev()).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					},
					Entry(
						"after a seek that found no domain",
						func(ctx SpecContext, i *domain.Iterator) {
							Expect(i.SeekGE(ctx, 100*telem.SecondTS)).To(BeFalse())
						},
					),
					Entry("after SetBounds", func(_ SpecContext, i *domain.Iterator) {
						i.SetBounds(telem.TimeRangeMax)
					}),
					Entry("after Close", func(_ SpecContext, i *domain.Iterator) {
						Expect(i.Close()).To(Succeed())
					}),
				)

				It("Should skip the rest of a domain after its head is deleted", func(
					ctx SpecContext,
				) {
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						(20 * telem.SecondTS).Range(25*telem.SecondTS),
						fixedOffsetAndTimeStamp(0, 20*telem.SecondTS),
						fixedOffsetAndTimeStamp(1, 25*telem.SecondTS),
					))
					Expect(i.Next()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(second))
					Expect(i.Close()).To(Succeed())
				})

				It("Should visit on Next only the part after its end of a write that "+
					"crosses its end", func(ctx SpecContext) {
					var (
						tail     = (25 * telem.SecondTS).Range(30 * telem.SecondTS)
						crossing = (25 * telem.SecondTS).Range(35 * telem.SecondTS)
					)
					i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					Expect(i.ReadRange()).To(Equal(first))
					MustSucceed(db.Delete(
						ctx,
						tail,
						fixedOffsetAndTimeStamp(1, tail.Start),
						fixedOffsetAndTimeStamp(2, tail.End),
					))
					writeDomain(ctx, db, crossing, []byte{4})
					Expect(i.Next()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(crossing))
					Expect(i.ReadRange()).To(Equal(first.End.Range(crossing.End)))
					Expect(i.Next()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(second))
					Expect(i.ReadRange()).To(Equal(second))
					Expect(i.Close()).To(Succeed())
				})

				It("Should visit on Next only the growth of its domain", func(
					ctx SpecContext,
				) {
					var (
						start = 60 * telem.SecondTS
						w     = MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start:            start,
							EnableAutoCommit: new(false),
						}))
						i = db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					)
					MustSucceed(w.Write([]byte{5}))
					Expect(
						w.CommitPrefix(ctx, start+telem.SecondTS, w.Len(), nil),
					).To(Succeed())
					Expect(i.SeekGE(ctx, start)).To(BeTrue())
					MustSucceed(w.Write([]byte{6}))
					Expect(
						w.CommitPrefix(ctx, start+2*telem.SecondTS, w.Len(), nil),
					).To(Succeed())
					Expect(i.Next()).To(BeTrue())
					Expect(
						i.TimeRange(),
					).To(Equal(start.Range(start + 2*telem.SecondTS)))
					Expect(i.ReadRange()).To(Equal(
						(start + telem.SecondTS).Range(start + 2*telem.SecondTS),
					))
					Expect(i.Next()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
					Expect(w.Close()).To(Succeed())
				})

				It("Should visit on Prev only the part before its start of a write "+
					"that holds its domain", func(ctx SpecContext) {
					wider := (15 * telem.SecondTS).Range(30 * telem.SecondTS)
					writeDomain(ctx, db, early, []byte{3})
					i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						early.Start.Range(first.End),
						fixedOffsetAndTimeStamp(0, early.Start),
						fixedOffsetAndTimeStamp(2, first.End),
					))
					writeDomain(ctx, db, wider, []byte{4})
					Expect(i.Prev()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(wider))
					Expect(i.ReadRange()).To(Equal(wider.Start.Range(first.Start)))
					Expect(i.Prev()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})

				It("Should visit on Prev only the part before its start of a write "+
					"that crosses its start", func(ctx SpecContext) {
					var (
						head     = (20 * telem.SecondTS).Range(25 * telem.SecondTS)
						crossing = (15 * telem.SecondTS).Range(25 * telem.SecondTS)
						before   = (5 * telem.SecondTS).Range(10 * telem.SecondTS)
					)
					writeDomain(ctx, db, before, []byte{3})
					i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						head,
						fixedOffsetAndTimeStamp(0, head.Start),
						fixedOffsetAndTimeStamp(1, head.End),
					))
					writeDomain(ctx, db, crossing, []byte{4})
					Expect(i.Prev()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(crossing))
					Expect(i.ReadRange()).To(Equal(crossing.Start.Range(first.Start)))
					Expect(i.Prev()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(before))
					Expect(i.Close()).To(Succeed())
				})

				It("Should not go back on Next after a write crosses its start", func(
					ctx SpecContext,
				) {
					var (
						head     = (20 * telem.SecondTS).Range(25 * telem.SecondTS)
						crossing = (15 * telem.SecondTS).Range(25 * telem.SecondTS)
					)
					i := DeferClose(
						db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
					)
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						head,
						fixedOffsetAndTimeStamp(0, head.Start),
						fixedOffsetAndTimeStamp(1, head.End),
					))
					writeDomain(ctx, db, crossing, []byte{4})
					Expect(i.Next()).To(BeTrue())
					Expect(i.TimeRange()).To(Equal(second))
				})

				It("Should not go forward on Prev after a write crosses its end", func(
					ctx SpecContext,
				) {
					var (
						tail     = (25 * telem.SecondTS).Range(30 * telem.SecondTS)
						crossing = (25 * telem.SecondTS).Range(35 * telem.SecondTS)
					)
					i := DeferClose(
						db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
					)
					Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
					MustSucceed(db.Delete(
						ctx,
						tail,
						fixedOffsetAndTimeStamp(1, tail.Start),
						fixedOffsetAndTimeStamp(2, tail.End),
					))
					writeDomain(ctx, db, crossing, []byte{4})
					Expect(i.Prev()).To(BeFalse())
				})

				Describe("A write in its domain after a delete of all of it", func() {
					var forward, backward *domain.Cursor
					BeforeEach(func(ctx SpecContext) {
						open := func() *domain.Cursor {
							c := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
							i := DeferClose(&c)
							Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
							return i
						}
						writeDomain(ctx, db, early, []byte{3})
						forward, backward = open(), open()
						MustSucceed(db.Delete(
							ctx,
							first,
							fixedOffsetAndTimeStamp(0, first.Start),
							fixedOffsetAndTimeStamp(2, first.End),
						))
					})

					// after and before are the parts of the write that a step visits.
					DescribeTable(
						"Should move on Next and Prev to the part of the write past "+
							"its domain, else to the domains around its domain",
						func(
							ctx SpecContext,
							tr, after, before telem.TimeRange,
						) {
							writeDomain(ctx, db, tr, []byte{4})
							Expect(forward.Next()).To(BeTrue())
							Expect(backward.Prev()).To(BeTrue())
							if after.IsZero() {
								Expect(forward.TimeRange()).To(Equal(second))
							} else {
								Expect(forward.TimeRange()).To(Equal(tr))
								Expect(forward.ReadRange()).To(Equal(after))
							}
							if before.IsZero() {
								Expect(backward.TimeRange()).To(Equal(early))
							} else {
								Expect(backward.TimeRange()).To(Equal(tr))
								Expect(backward.ReadRange()).To(Equal(before))
							}
						},
						Entry(
							"inside it",
							(22*telem.SecondTS).Range(28*telem.SecondTS),
							telem.TimeRangeZero,
							telem.TimeRangeZero,
						),
						Entry(
							"at its start",
							(20*telem.SecondTS).Range(28*telem.SecondTS),
							telem.TimeRangeZero,
							telem.TimeRangeZero,
						),
						Entry(
							"at its end",
							(22*telem.SecondTS).Range(30*telem.SecondTS),
							telem.TimeRangeZero,
							telem.TimeRangeZero,
						),
						Entry(
							"over all of it",
							first,
							telem.TimeRangeZero,
							telem.TimeRangeZero,
						),
						Entry(
							"holding it and ending with it",
							(15*telem.SecondTS).Range(30*telem.SecondTS),
							telem.TimeRangeZero,
							(15*telem.SecondTS).Range(20*telem.SecondTS),
						),
						Entry(
							"holding it and starting with it",
							(20*telem.SecondTS).Range(35*telem.SecondTS),
							(30*telem.SecondTS).Range(35*telem.SecondTS),
							telem.TimeRangeZero,
						),
						Entry(
							"holding all of it",
							(15*telem.SecondTS).Range(35*telem.SecondTS),
							(30*telem.SecondTS).Range(35*telem.SecondTS),
							(15*telem.SecondTS).Range(20*telem.SecondTS),
						),
					)

					It("Should move on Prev from a part that Next visited to the "+
						"part before it, once", func(ctx SpecContext) {
						wider := (15 * telem.SecondTS).Range(35 * telem.SecondTS)
						writeDomain(ctx, db, wider, []byte{4})
						Expect(forward.Next()).To(BeTrue())
						Expect(
							forward.ReadRange(),
						).To(Equal(first.End.Range(wider.End)))
						Expect(forward.Prev()).To(BeTrue())
						Expect(forward.TimeRange()).To(Equal(wider))
						Expect(
							forward.ReadRange(),
						).To(Equal(wider.Start.Range(first.End)))
						Expect(forward.Prev()).To(BeTrue())
						Expect(forward.TimeRange()).To(Equal(early))
					})

					It("Should move on Next from a part that Prev visited to the "+
						"part after it, once", func(ctx SpecContext) {
						wider := (15 * telem.SecondTS).Range(35 * telem.SecondTS)
						writeDomain(ctx, db, wider, []byte{4})
						Expect(backward.Prev()).To(BeTrue())
						Expect(
							backward.ReadRange(),
						).To(Equal(wider.Start.Range(first.Start)))
						Expect(backward.Next()).To(BeTrue())
						Expect(backward.TimeRange()).To(Equal(wider))
						Expect(
							backward.ReadRange(),
						).To(Equal(first.Start.Range(wider.End)))
						Expect(backward.Next()).To(BeTrue())
						Expect(backward.TimeRange()).To(Equal(second))
					})
				})

				Describe("A write inside its domain after a delete", func() {
					var (
						wide = (60 * telem.SecondTS).SpanRange(10 * telem.Second)
						cut  = (62 * telem.SecondTS).Range(65 * telem.SecondTS)
						mid  = (63 * telem.SecondTS).Range(64 * telem.SecondTS)
						i    *domain.Iterator
					)
					BeforeEach(func(ctx SpecContext) {
						writeDomain(ctx, db, wide, []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
						i = DeferClose(
							db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
						)
						Expect(i.SeekGE(ctx, wide.Start)).To(BeTrue())
						MustSucceed(db.Delete(
							ctx,
							cut,
							fixedOffsetAndTimeStamp(2, cut.Start),
							fixedOffsetAndTimeStamp(5, cut.End),
						))
						writeDomain(ctx, db, mid, []byte{10})
					})

					It("Should not visit the write on Next", func() {
						Expect(i.Next()).To(BeFalse())
					})

					It("Should move on Prev to the domain before its domain", func() {
						Expect(i.Prev()).To(BeTrue())
						Expect(i.TimeRange()).To(Equal(second))
					})
				})

				// The race is in the index, not the FS. On the OS FS, a sync on each
				// write slows the writers, so the check runs on the memory FS.
				if fsName == "memFS" {
					It("Should find a domain while earlier domains are inserted", func(
						ctx SpecContext,
					) {
						const (
							inserts = 512
							seeks   = 4096
						)
						var wg sync.WaitGroup
						wg.Go(func() {
							defer GinkgoRecover()
							for n := range inserts {
								start := telem.TimeStamp(
									inserts-n,
								) * telem.MillisecondTS
								writeDomain(
									ctx,
									db,
									start.SpanRange(telem.Microsecond),
									[]byte{1},
								)
							}
						})
						wg.Go(func() {
							defer GinkgoRecover()
							i := db.OpenIterator(
								domain.IterRange(second.Start.SpanRange(0)),
							)
							for range seeks {
								Expect(i.SeekFirst(ctx)).To(BeTrue())
							}
							Expect(i.Close()).To(Succeed())
						})
						wg.Wait()
					})
				}
			})
			Describe("Valid", func() {
				It("Should return false on an iterator with zero span bounds", func() {
					i := db.OpenIterator(domain.IteratorConfig{
						Bounds: (10 * telem.SecondTS).SpanRange(0),
					})
					Expect(i.Valid()).To(BeFalse())
					Expect(i.Close()).To(Succeed())
				})
			})
			Describe("SeekFirst + SeekLast", Ordered, func() {
				BeforeEach(func(ctx SpecContext) {
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(30 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
				})
				DescribeTable(
					"SeekFirst",
					func(ctx SpecContext,
						ts telem.TimeStamp,
						expectedResult bool,
						expectedFirst telem.TimeRange,
					) {
						i := db.OpenIterator(
							domain.IterRange(ts.SpanRange(telem.TimeSpanMax)),
						)
						Expect(i.SeekFirst(ctx)).To(Equal(expectedResult))
						if expectedResult {
							Expect(i.TimeRange()).To(Equal(expectedFirst))
						}
						Expect(i.Close()).To(Succeed())
					},
					Entry("Bound start equal to domain start",
						10*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Bound end equal to domain start",
						20*telem.SecondTS,
						true,
						(30*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry(`
				Bound start strictly greater than domain start and strictly less than
				domain end
			`,
						15*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry(
						"Bound start strictly less than start of first defined domain",
						5*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry(
						"Bound start strictly greater than end of last defined domain",
						40*telem.SecondTS,
						false,
						telem.TimeRangeZero,
					),
				)
				DescribeTable("SeekLast",
					func(ctx SpecContext,
						ts telem.TimeStamp,
						expectedResult bool,
						expectedLast telem.TimeRange,
					) {
						tr := telem.TimeRange{Start: 0, End: ts}
						c := db.OpenCursor(domain.IterRange(tr))
						Expect(c.SeekLast(ctx)).To(Equal(expectedResult))
						Expect(c.TimeRange()).To(Equal(expectedLast))
						Expect(c.Close()).To(Succeed())
					},
					Entry("Bound end equal to domain end",
						40*telem.SecondTS,
						true,
						(30*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Bound end equal to domain start",
						30*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry(`
					Bound end strictly greater than domain start and strictly less than
					domain end
			`,
						35*telem.SecondTS,
						true,
						(30*telem.SecondTS).SpanRange(10*telem.Second),
					),
				)
			})

			Describe("SeekGE + SeekLE", Ordered, func() {
				BeforeEach(func(ctx SpecContext) {
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3},
					)
					writeDomain(
						ctx,
						db,
						(30 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(50 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{7, 8, 9},
					)
				})

				DescribeTable("SeekGE",
					func(ctx SpecContext,
						ts telem.TimeStamp,
						expectedResult bool,
						expectedRange telem.TimeRange,
					) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekGE(ctx, ts)).To(Equal(expectedResult))
						if expectedResult {
							Expect(i.TimeRange()).To(Equal(expectedRange))
						}
						Expect(i.Close()).To(Succeed())
					},
					Entry("Exact match at first domain start",
						10*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Within first domain",
						15*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Between first and second domain",
						25*telem.SecondTS,
						true,
						(30*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Exact match at last domain end",
						60*telem.SecondTS,
						false,
						telem.TimeRangeZero,
					),
					Entry("Before first domain",
						5*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("After last domain",
						70*telem.SecondTS,
						false,
						telem.TimeRangeZero,
					),
				)

				DescribeTable("SeekLE",
					func(ctx SpecContext,
						ts telem.TimeStamp,
						expectedResult bool,
						expectedRange telem.TimeRange,
					) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekLE(ctx, ts)).To(Equal(expectedResult))
						if expectedResult {
							Expect(i.TimeRange()).To(Equal(expectedRange))
						}
						Expect(i.Close()).To(Succeed())
					},
					Entry("Exact match at first domain start",
						10*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Within first domain",
						15*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Between first and second domain",
						25*telem.SecondTS,
						true,
						(10*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Exact match at last domain end",
						60*telem.SecondTS,
						true,
						(50*telem.SecondTS).SpanRange(10*telem.Second),
					),
					Entry("Before first domain",
						5*telem.SecondTS,
						false,
						telem.TimeRangeZero,
					),
					Entry("After last domain",
						70*telem.SecondTS,
						true,
						(50*telem.SecondTS).SpanRange(10*telem.Second),
					),
				)

				It("Should handle closed iterator correctly", func(ctx SpecContext) {
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.Close()).To(Succeed())
					Expect(i.SeekGE(ctx, 10*telem.SecondTS)).To(BeFalse())
					Expect(i.SeekLE(ctx, 10*telem.SecondTS)).To(BeFalse())
				})

				// The race is in the index, not the FS. On the OS FS, a sync on each
				// write slows the writers, so the check runs on the memory FS.
				if fsName == "memFS" {
					It(
						"Should move between domains while domains are written before them",
						func(ctx SpecContext) {
							first := (1000 * telem.SecondTS).SpanRange(telem.Second)
							second := (2000 * telem.SecondTS).SpanRange(telem.Second)
							for _, tr := range []telem.TimeRange{first, second} {
								writeDomain(ctx, db, tr, []byte{1})
							}
							var finished atomic.Bool
							written := make(chan error, 1)
							go func() {
								var err error
								for s := 100; s < 1000 && err == nil; s++ {
									err = testutil.WriteDomain(
										ctx,
										db,
										(telem.TimeStamp(s) * telem.SecondTS).
											SpanRange(telem.Second),
										[]byte{1},
									)
								}
								finished.Store(true)
								written <- err
							}()
							i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							DeferCleanup(func() {
								Eventually(written).Should(Receive(BeNil()))
								Expect(i.Close()).To(Succeed())
							})
							for !finished.Load() {
								Expect(i.SeekGE(ctx, first.Start)).To(BeTrue())
								Expect(i.TimeRange()).To(Equal(first))
								Expect(i.Next()).To(BeTrue())
								Expect(i.TimeRange()).To(Equal(second))
								Expect(i.SeekLE(ctx, second.Start)).To(BeTrue())
								Expect(i.TimeRange()).To(Equal(second))
								Expect(i.Prev()).To(BeTrue())
								Expect(i.TimeRange()).To(Equal(first))
							}
						},
					)
				}
			})

			Describe("Exhaustion", func() {
				BeforeEach(func(ctx SpecContext) {
					writeDomain(
						ctx,
						db,
						(50 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(60 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(10 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(30 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
				})
				Context("Requests", func() {
					It(
						"Should return false when the iterator is exhausted",
						func(ctx SpecContext) {
							iter := db.OpenIterator(domain.IteratorConfig{
								Bounds: (15 * telem.SecondTS).SpanRange(
									45 * telem.Second,
								),
							})
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(
								iter.TimeRange(),
							).To(Equal((10 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(iter.Alignment().DomainIndex()).To(Equal(uint32(0)))
							Expect(iter.Next()).To(BeTrue())
							Expect(
								iter.TimeRange(),
							).To(Equal((30 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Next()).To(BeTrue())
							Expect(iter.Alignment().DomainIndex()).To(Equal(uint32(2)))
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(
								iter.TimeRange(),
							).To(Equal((50 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Next()).To(BeFalse())
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(iter.Alignment().DomainIndex()).To(Equal(uint32(2)))
							Expect(iter.Close()).To(Succeed())
						},
					)
				})
				Context("Responses", func() {
					It(
						"Should return false when the iterator is exhausted",
						func(ctx SpecContext) {
							iter := db.OpenCursor(domain.IteratorConfig{
								Bounds: (15 * telem.SecondTS).SpanRange(
									45 * telem.Second,
								),
							})
							Expect(iter.SeekLast(ctx)).To(BeTrue())
							Expect(
								iter.TimeRange(),
							).To(Equal((50 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Prev()).To(BeTrue())
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(
								iter.TimeRange(),
							).To(Equal((30 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Prev()).To(BeTrue())
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(
								iter.TimeRange(),
							).To(Equal((10 * telem.SecondTS).SpanRange(10 * telem.Second)))
							Expect(iter.Prev()).To(BeFalse())
							Expect(iter.Size()).To(Equal(telem.Byte * 6))
							Expect(iter.Alignment().DomainIndex()).To(Equal(uint32(0)))
							Expect(iter.Close()).To(Succeed())
						},
					)
				})
			})

			Describe("Reader", func() {
				BeforeEach(func(ctx SpecContext) {
					writeDomain(
						ctx,
						db,
						(50 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{1, 2, 3, 4, 5, 6},
					)
					writeDomain(
						ctx,
						db,
						(60 * telem.SecondTS).SpanRange(10*telem.Second),
						[]byte{6, 7, 8, 9, 10, 11},
					)
				})
				It(
					"Should return a reader that can be used to read telemetry from the current domain",
					func(ctx SpecContext) {
						i := db.OpenIterator(domain.IteratorConfig{
							Bounds: (50 * telem.SecondTS).SpanRange(21 * telem.Second),
						})
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((50 * telem.SecondTS).SpanRange(10 * telem.Second)))
						r := MustSucceed(i.OpenReader(ctx))
						Expect(r.Size()).To(Equal(telem.Byte * 6))
						b := make([]byte, 6)
						n := MustSucceed(r.ReadAt(b, 0))
						Expect(n).To(Equal(6))
						Expect(b).To(Equal([]byte{1, 2, 3, 4, 5, 6}))
						Expect(r.Close()).To(Succeed())

						Expect(i.Next()).To(BeTrue())
						Expect(
							i.TimeRange(),
						).To(Equal((60 * telem.SecondTS).SpanRange(10 * telem.Second)))
						r = MustSucceed(i.OpenReader(ctx))
						b = make([]byte, 3)
						n = MustSucceed(r.ReadAt(b, 0))
						Expect(r.Size()).To(Equal(telem.Byte * 6))
						Expect(n).To(Equal(3))
						Expect(b).To(Equal([]byte{6, 7, 8}))
						n = MustSucceed(r.ReadAt(b, 3))
						Expect(n).To(Equal(3))
						Expect(b).To(Equal([]byte{9, 10, 11}))
						Expect(r.Close()).To(Succeed())
						Expect(i.Next()).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					},
				)
				It(
					"Should allocate at most the reader and its file handle",
					func(ctx SpecContext) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						var err error
						allocs := testing.AllocsPerRun(100, func() {
							r, openErr := i.OpenReader(ctx)
							if openErr != nil {
								err = errors.Join(err, openErr)
								return
							}
							err = errors.Join(err, r.Close())
						})
						Expect(err).ToNot(HaveOccurred())
						Expect(allocs).To(BeNumerically("<=", 2))
						Expect(i.Close()).To(Succeed())
					},
				)
			})

			Describe("Close", func() {
				It(
					"Should not allow operations on a closed iterator",
					func(ctx SpecContext) {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(i.Close()).To(Succeed())
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.SeekLE(ctx, 0)).To(BeFalse())
						Expect(i.SeekGE(ctx, 0)).To(BeFalse())
						Expect(i.Next()).To(BeFalse())
						Expect(i.Prev()).To(BeFalse())
						Expect(i.Valid()).To(BeFalse())
						Expect(
							i.OpenReader(ctx),
						).Error().
							To(MatchError(domain.ErrIteratorClosed))
					},
				)

				It(
					"Should give an iterator that cannot be used when the db is closed",
					func(ctx SpecContext) {
						writeDomain(
							ctx,
							db,
							(0 * telem.SecondTS).Range(10*telem.SecondTS),
							[]byte{1, 2, 3, 4},
						)
						Expect(db.Close()).To(Succeed())
						r := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						Expect(r.SeekFirst(ctx)).To(BeFalse())
						Expect(r.Close()).To(Succeed())
					},
				)

				It("Should keep the db open until the iterator closes", func() {
					fs := openFS()
					db := MustSucceed(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(db.Close()).To(MatchError(resource.ErrOpen))
					Expect(i.Close()).To(Succeed())
					Expect(db.Close()).To(Succeed())
				})

				It("Should release the db only once when closed twice", func() {
					fs := openFS()
					db := MustSucceed(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
					first := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					second := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(first.Close()).To(Succeed())
					Expect(first.Close()).To(Succeed())
					Expect(db.Close()).To(MatchError(resource.ErrOpen))
					Expect(second.Close()).To(Succeed())
					Expect(db.Close()).To(Succeed())
				})

				It("Should allocate at most the iterator", func() {
					var err error
					allocs := testing.AllocsPerRun(100, func() {
						i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
						err = errors.Join(err, i.Close())
					})
					Expect(err).ToNot(HaveOccurred())
					Expect(allocs).To(BeNumerically("<=", 1))
				})
			})
		})
	}
})
