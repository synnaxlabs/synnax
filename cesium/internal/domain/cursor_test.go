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
	"github.com/synnaxlabs/cesium/internal/testutil"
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
				Expect(testutil.WriteDomain(ctx, db, first, []byte{1, 2})).To(Succeed())
				Expect(testutil.WriteDomain(ctx, db, second, []byte{3})).To(Succeed())
			})

			DescribeTable(
				"Should move over the domains of the DB in time order, and hold the "+
					"DB until it closes",
				func(ctx SpecContext, open func(domain.IteratorConfig) domain.Cursor) {
					c := open(domain.IterRange(telem.TimeRangeMax))
					Expect(db.Holds()).To(Equal(int64(1)))
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.Valid()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(first))
					Expect(c.Size()).To(Equal(telem.Size(2)))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(0, 0)))
					Expect(c.Location()).To(BeZero())
					Expect(c.Clock()).To(BeZero())
					r := MustSucceed(c.OpenReader(ctx))
					b := make([]byte, 2)
					Expect(r.ReadAt(b, 0)).To(Equal(2))
					Expect(b).To(Equal([]byte{1, 2}))
					Expect(r.Close()).To(Succeed())
					Expect(c.Next()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(second))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(1, 0)))
					Expect(c.Next()).To(BeFalse())
					Expect(c.SeekLast(ctx)).To(BeTrue())
					Expect(c.Prev()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(first))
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

			It("Should give the clock that the current range of its ranges names",
				func(ctx SpecContext) {
					it := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					c := domain.NewCursor(clockedRanges{it}, telem.TimeRangeMax)
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.Clock()).To(Equal(uint32(7)))
					Expect(c.Close()).To(Succeed())
				})
		})
	}
})

// clockedRanges is ranges whose segments all name clock 7.
type clockedRanges struct{ *domain.Iterator }

func (clockedRanges) Clock() uint32 { return 7 }
