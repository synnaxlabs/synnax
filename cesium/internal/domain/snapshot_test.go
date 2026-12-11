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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Snapshot", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db *domain.DB
				// span returns the time range of the domain that starts at s seconds.
				span = func(s telem.TimeStamp) telem.TimeRange {
					return (s * telem.SecondTS).SpanRange(5 * telem.Second)
				}
			)
			BeforeEach(func(ctx SpecContext) {
				// Each domain fills a file of its own, and the DB collects any deleted
				// bytes.
				db = MustOpen(domain.Open(domain.Config{
					FS:              openFS(),
					FileSize:        1 * telem.Byte,
					GCThreshold:     math.SmallestNonzeroFloat32,
					Instrumentation: PanicLogger(),
				}))
				for k, s := range []telem.TimeStamp{10, 20, 30, 40, 50} {
					writeDomain(ctx, db, span(s), []byte{byte(k)})
				}
			})
			// remove deletes the domain that starts at s seconds.
			remove := func(ctx context.Context, s telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed(db.Delete(ctx, span(s), fixedOffset(0), fixedOffset(1)))
			}
			// read returns the byte of the domain at c.
			read := func(ctx context.Context, c *domain.Cursor) byte {
				GinkgoHelper()
				r := MustSucceed(c.OpenReader(ctx))
				b := make([]byte, 1)
				MustSucceed(r.ReadAt(b, 0))
				Expect(r.Close()).To(Succeed())
				return b[0]
			}

			It("Should count each delete that changes the domains", func(
				ctx SpecContext,
			) {
				Expect(db.Deletes()).To(BeZero())
				remove(ctx, 20)
				Expect(db.Deletes()).To(Equal(uint64(1)))
				Expect(db.Delete(
					ctx,
					(60 * telem.SecondTS).SpanRange(telem.Second),
					fixedOffset(0),
					fixedOffset(0),
				)).To(BeEmpty())
				Expect(db.Deletes()).To(Equal(uint64(1)))
			})

			It("Should move a cursor over the domains around the range, at their "+
				"positions before a later delete", func(ctx SpecContext) {
				var s domain.Snapshot
				db.Snapshot(&s, span(40))
				remove(ctx, 40)
				Expect(s.Deletes()).To(BeZero())
				Expect(db.Deletes()).To(Equal(uint64(1)))
				c := s.OpenCursor(domain.IterRange(telem.TimeRangeMax))
				Expect(c.SeekFirst(ctx)).To(BeTrue())
				Expect(c.TimeRange()).To(Equal(span(30)))
				Expect(c.Alignment()).To(Equal(telem.NewAlignment(2, 0)))
				Expect(c.Next()).To(BeTrue())
				Expect(c.TimeRange()).To(Equal(span(40)))
				Expect(c.Alignment()).To(Equal(telem.NewAlignment(3, 0)))
				Expect(read(ctx, &c)).To(Equal(byte(3)))
				Expect(c.Next()).To(BeTrue())
				Expect(c.TimeRange()).To(Equal(span(50)))
				Expect(c.Alignment()).To(Equal(telem.NewAlignment(4, 0)))
				Expect(c.Next()).To(BeFalse())
				Expect(c.SeekLE(ctx, 25*telem.SecondTS)).To(BeFalse())
				Expect(c.Close()).To(Succeed())
				Expect(db.Holds()).To(BeZero())
			})

			It("Should fail to read a domain of the snapshot that garbage collection "+
				"removed", func(ctx SpecContext) {
				var s domain.Snapshot
				db.Snapshot(&s, span(40))
				remove(ctx, 40)
				Expect(db.GarbageCollect(ctx)).To(Succeed())
				c := s.OpenCursor(domain.IterRange(telem.TimeRangeMax))
				Expect(c.SeekGE(ctx, 40*telem.SecondTS)).To(BeTrue())
				Expect(c.TimeRange()).To(Equal(span(40)))
				Expect(c.OpenReader(ctx)).Error().
					To(MatchError(domain.ErrDeletedDuringRead))
				Expect(c.Next()).To(BeTrue())
				Expect(read(ctx, &c)).To(Equal(byte(4)))
				Expect(c.Close()).To(Succeed())
			})

			It("Should set a reused snapshot to the domains around its new range, at "+
				"the count of deletes then", func(ctx SpecContext) {
				var s domain.Snapshot
				db.Snapshot(&s, span(40))
				remove(ctx, 40)
				db.Snapshot(&s, (5 * telem.SecondTS).SpanRange(telem.Second))
				Expect(s.Deletes()).To(Equal(uint64(1)))
				c := s.OpenCursor(domain.IterRange(telem.TimeRangeMax))
				Expect(c.SeekFirst(ctx)).To(BeTrue())
				Expect(c.TimeRange()).To(Equal(span(10)))
				Expect(c.Alignment()).To(Equal(telem.NewAlignment(0, 0)))
				Expect(c.Next()).To(BeFalse())
				Expect(c.Close()).To(Succeed())
			})

			It("Should copy no domain of a DB that holds none", func(ctx SpecContext) {
				empty := MustOpen(domain.Open(domain.Config{
					FS:              openFS(),
					Instrumentation: PanicLogger(),
				}))
				var s domain.Snapshot
				empty.Snapshot(&s, span(10))
				c := s.OpenCursor(domain.IterRange(telem.TimeRangeMax))
				Expect(c.SeekFirst(ctx)).To(BeFalse())
				Expect(c.Close()).To(Succeed())
			})
		})
	}
})
