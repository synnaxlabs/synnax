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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cursor", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db     *domain.DB
				first  = (20 * telem.SecondTS).SpanRange(10 * telem.Second)
				second = (40 * telem.SecondTS).SpanRange(10 * telem.Second)
			)
			BeforeEach(func(ctx SpecContext) {
				db = MustOpen(domain.Open(domain.Config{
					FS:              openFS(),
					Instrumentation: PanicLogger(),
				}))
				writeDomain(ctx, db, first, []byte{1, 2})
				writeDomain(ctx, db, second, []byte{3})
			})

			DescribeTable(
				"Should move over the domains of the DB in time order, and hold the "+
					"DB until it closes",
				func(ctx SpecContext, open func(domain.IteratorConfig) domain.Cursor) {
					c := open(domain.IterRange(telem.TimeRangeMax))
					Expect(db.Holds()).To(Equal(int64(1)))
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.Valid()).To(BeTrue())
					Expect(c.Current()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(first))
					Expect(c.ReadRange()).To(Equal(first))
					Expect(c.First()).To(Equal(first.Start))
					Expect(c.Size()).To(Equal(telem.Size(2)))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(0, 0)))
					Expect(c.Location()).To(BeZero())
					Expect(c.Clock()).To(BeZero())
					Expect(c.DataType()).To(BeEmpty())
					Expect(c.Error()).To(Succeed())
					Expect(c.Samples()).To(BeZero())
					r := MustSucceed(c.OpenReader(ctx))
					b := make([]byte, 2)
					Expect(r.ReadAt(b, 0)).To(Equal(2))
					Expect(b).To(Equal([]byte{1, 2}))
					Expect(r.Close()).To(Succeed())
					Expect(c.Next()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(second))
					Expect(c.ReadRange()).To(Equal(second))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(1, 0)))
					Expect(c.Next()).To(BeFalse())
					Expect(c.Current()).To(BeFalse())
					Expect(c.SeekLast(ctx)).To(BeTrue())
					Expect(c.Prev()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(first))
					Expect(c.ReadRange()).To(Equal(first))
					Expect(c.Prev()).To(BeFalse())
					Expect(c.SeekLE(ctx, 35*telem.SecondTS)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(first))
					Expect(c.SeekGE(ctx, 35*telem.SecondTS)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(second))
					c.SetBounds(second)
					Expect(c.Valid()).To(BeFalse())
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(second))
					Expect(c.Close()).To(Succeed())
					Expect(db.Holds()).To(BeZero())
				},
				Entry(
					"a cursor of the old layout",
					func(cfg domain.IteratorConfig) domain.Cursor {
						return db.OpenCursor(cfg)
					},
				),
				Entry(
					"a cursor of other ranges",
					func(cfg domain.IteratorConfig) domain.Cursor {
						return domain.NewCursor(db.OpenIterator(cfg), cfg.Bounds)
					},
				),
			)

			DescribeTable(
				"Should open a cursor in the bounds of its config",
				func(ctx SpecContext, open func(domain.IteratorConfig) domain.Cursor) {
					c := open(domain.IterRange(second))
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(second))
					Expect(c.Prev()).To(BeFalse())
					Expect(c.Close()).To(Succeed())
				},
				Entry(
					"a cursor of the old layout",
					func(cfg domain.IteratorConfig) domain.Cursor {
						return db.OpenCursor(cfg)
					},
				),
				Entry(
					"a cursor of other ranges that open in wider bounds",
					func(cfg domain.IteratorConfig) domain.Cursor {
						return domain.NewCursor(
							db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
							cfg.Bounds,
						)
					},
				),
			)

			Describe("Reload", func() {
				var c domain.Cursor
				BeforeEach(func() {
					c = db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					DeferCleanup(func() { Expect(c.Close()).To(Succeed()) })
				})
				deleteDomain := func(ctx SpecContext, tr telem.TimeRange, size telem.Size) {
					GinkgoHelper()
					MustSucceed(db.Delete(
						ctx,
						tr,
						fixedOffsetAndTimeStamp(0, tr.Start),
						fixedOffsetAndTimeStamp(size, tr.End),
					))
				}

				DescribeTable(
					"Should repeat the last move from where it started, and load the "+
						"domain that the DB holds there now",
					func(
						ctx SpecContext,
						move func(SpecContext, *domain.Cursor) bool,
						loaded telem.TimeRange,
						size telem.Size,
						rewritten telem.TimeRange,
					) {
						Expect(move(ctx, &c)).To(BeTrue())
						Expect(c.TimeRange()).To(Equal(loaded))
						deleteDomain(ctx, loaded, size)
						writeDomain(ctx, db, rewritten, []byte{4})
						Expect(c.Reload(ctx)).To(BeTrue())
						Expect(c.TimeRange()).To(Equal(rewritten))
						Expect(c.ReadRange()).To(Equal(rewritten))
						Expect(c.Size()).To(Equal(telem.Size(1)))
					},
					Entry(
						"SeekFirst",
						func(ctx SpecContext, c *domain.Cursor) bool {
							return c.SeekFirst(ctx)
						},
						first,
						telem.Size(2),
						(22*telem.SecondTS).Range(28*telem.SecondTS),
					),
					Entry(
						"SeekLE",
						func(ctx SpecContext, c *domain.Cursor) bool {
							return c.SeekLE(ctx, 25*telem.SecondTS)
						},
						first,
						telem.Size(2),
						(22*telem.SecondTS).Range(28*telem.SecondTS),
					),
					Entry(
						"SeekGE",
						func(ctx SpecContext, c *domain.Cursor) bool {
							return c.SeekGE(ctx, 15*telem.SecondTS)
						},
						first,
						telem.Size(2),
						(22*telem.SecondTS).Range(28*telem.SecondTS),
					),
					Entry(
						"Next",
						func(ctx SpecContext, c *domain.Cursor) bool {
							return c.SeekFirst(ctx) && c.Next()
						},
						second,
						telem.Size(1),
						(42*telem.SecondTS).Range(48*telem.SecondTS),
					),
					Entry(
						"Prev",
						func(ctx SpecContext, c *domain.Cursor) bool {
							return c.SeekGE(ctx, second.Start) && c.Prev()
						},
						first,
						telem.Size(2),
						(22*telem.SecondTS).Range(28*telem.SecondTS),
					),
				)

				It("Should return false when the DB no longer holds a domain that the "+
					"last move can load", func(ctx SpecContext) {
					Expect(c.SeekGE(ctx, second.Start)).To(BeTrue())
					Expect(c.Prev()).To(BeTrue())
					deleteDomain(ctx, first, 2)
					Expect(c.Reload(ctx)).To(BeFalse())
				})

				It("Should return false before the first move", func(ctx SpecContext) {
					Expect(c.Reload(ctx)).To(BeFalse())
				})

				It("Should return false after SetBounds", func(ctx SpecContext) {
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					c.SetBounds(telem.TimeRangeMax)
					Expect(c.Reload(ctx)).To(BeFalse())
				})

				It("Should panic on a cursor of other ranges", func(ctx SpecContext) {
					other := domain.NewCursor(
						db.OpenIterator(domain.IterRange(telem.TimeRangeMax)),
						telem.TimeRangeMax,
					)
					DeferCleanup(func() { Expect(other.Close()).To(Succeed()) })
					Expect(other.SeekFirst(ctx)).To(BeTrue())
					Expect(func() { other.Reload(ctx) }).To(
						PanicWith("domain: Reload of a cursor of other ranges"),
					)
				})
			})

			It(
				"Should give the clock, first stamp, samples, and type that its ranges name",
				func(ctx SpecContext) {
					it := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					c := domain.NewCursor(clockedRanges{it}, telem.TimeRangeMax)
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.Clock()).To(Equal(uint32(7)))
					Expect(c.First()).To(Equal(25 * telem.SecondTS))
					Expect(c.Samples()).To(Equal(int64(3)))
					Expect(c.DataType()).To(Equal(telem.Float64T))
					Expect(c.Close()).To(Succeed())
				},
			)

			It("Should give the error that stopped a move of its ranges", func() {
				it := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
				c := domain.NewCursor(failedRanges{it}, telem.TimeRangeMax)
				Expect(c.Error()).To(MatchError(ErrFault))
				Expect(c.Close()).To(Succeed())
			})
		})
	}
})

// clockedRanges is ranges whose segments all name clock 7 and type float64, and whose
// ranges all start with a sample at 25 s and hold 3 samples.
type clockedRanges struct{ *domain.Iterator }

func (clockedRanges) Clock() uint32 { return 7 }

// failedRanges is ranges that a failed move stopped.
type failedRanges struct{ *domain.Iterator }

func (failedRanges) Error() error { return ErrFault }

func (clockedRanges) First() telem.TimeStamp { return 25 * telem.SecondTS }

func (clockedRanges) Samples() int64 { return 3 }

func (clockedRanges) DataType() telem.DataType { return telem.Float64T }
