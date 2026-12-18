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

var _ = Describe("Version", func() {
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

			// starts returns the start of each domain of v.
			starts := func(ctx context.Context, v *domain.Version) []telem.TimeStamp {
				GinkgoHelper()
				c := v.OpenCursor(domain.IterRange(telem.TimeRangeMax))
				var starts []telem.TimeStamp
				for ok := c.SeekFirst(ctx); ok; ok = c.Next() {
					starts = append(starts, c.TimeRange().Start/telem.SecondTS)
				}
				Expect(c.Close()).To(Succeed())
				return starts
			}

			Describe("Snapshot", func() {
				It("Should keep the count that the reader holds while no delete "+
					"changed it", func(ctx SpecContext) {
					deletes := db.Snapshot(0, false)
					Expect(db.Snapshot(deletes, true)).To(Equal(deletes))
					remove(ctx, 20)
					Expect(starts(ctx, MustSucceed(db.Version(deletes)))).
						To(Equal([]telem.TimeStamp{10, 20, 30, 40, 50}))
					db.ReleaseSnapshot(deletes)
					Expect(db.Version(deletes)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
				})

				It("Should hold the count of deletes now in place of the count that "+
					"the reader held, once a delete changed it", func(ctx SpecContext) {
					first := db.Snapshot(0, false)
					remove(ctx, 20)
					second := db.Snapshot(first, true)
					Expect(second).To(Equal(uint64(1)))
					Expect(db.Version(first)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					remove(ctx, 40)
					Expect(starts(ctx, MustSucceed(db.Version(second)))).
						To(Equal([]telem.TimeStamp{10, 30, 40, 50}))
					db.ReleaseSnapshot(second)
				})
			})

			Describe("ReleaseSnapshot", func() {
				It("Should drop the version once the last reader that holds its "+
					"count releases it", func(ctx SpecContext) {
					a := db.Snapshot(0, false)
					b := db.Snapshot(0, false)
					remove(ctx, 40)
					db.ReleaseSnapshot(a)
					Expect(starts(ctx, MustSucceed(db.Version(b)))).
						To(Equal([]telem.TimeStamp{10, 20, 30, 40, 50}))
					db.ReleaseSnapshot(b)
					Expect(db.Version(b)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
				})

				It("Should panic for a count that no reader holds", func() {
					Expect(func() { db.ReleaseSnapshot(0) }).
						To(PanicWith(ContainSubstring("no reader holds")))
				})
			})

			Describe("Version", func() {
				It("Should move a cursor over the domains as they were before the "+
					"delete that kept them, at their positions then", func(
					ctx SpecContext,
				) {
					deletes := db.Snapshot(0, false)
					DeferCleanup(func() { db.ReleaseSnapshot(deletes) })
					Expect(deletes).To(BeZero())
					remove(ctx, 40)
					Expect(db.Deletes()).To(Equal(uint64(1)))
					v := MustSucceed(db.Version(deletes))
					c := v.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					Expect(c.SeekFirst(ctx)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(span(10)))
					Expect(c.SeekGE(ctx, 35*telem.SecondTS)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(span(40)))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(3, 0)))
					Expect(read(ctx, &c)).To(Equal(byte(3)))
					Expect(c.Next()).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(span(50)))
					Expect(c.Alignment()).To(Equal(telem.NewAlignment(4, 0)))
					Expect(c.Next()).To(BeFalse())
					Expect(c.Close()).To(Succeed())
					Expect(db.Holds()).To(BeZero())
				})

				It("Should show each commit of a staged domain once its group "+
					"publishes, after the delete that kept the version", func(
					ctx SpecContext,
				) {
					// A commit that fills its file moves the writer to a new domain, so
					// this DB has room for both commits of one domain.
					db2 := MustOpen(domain.Open(domain.Config{
						FS:              openFS(),
						FileSize:        1 * telem.Kilobyte,
						Instrumentation: PanicLogger(),
					}))
					for k, s := range []telem.TimeStamp{10, 20} {
						writeDomain(ctx, db2, span(s), []byte{byte(k)})
					}
					w := MustSucceed(db2.OpenWriter(ctx, domain.WriterConfig{
						Start: 60 * telem.SecondTS,
					}))
					MustSucceed(w.Write([]byte{5, 6}))
					var gA, gB domain.Group
					Expect(w.CommitPrefix(ctx, 61*telem.SecondTS, 1, &gA)).To(Succeed())
					Expect(w.CommitPrefix(ctx, 62*telem.SecondTS, 2, &gB)).To(Succeed())
					Expect(w.Close()).To(Succeed())
					deletes := db2.Snapshot(0, false)
					DeferCleanup(func() { db2.ReleaseSnapshot(deletes) })
					MustSucceed(
						db2.Delete(ctx, span(20), fixedOffset(0), fixedOffset(1)),
					)
					v := MustSucceed(db2.Version(deletes))
					Expect(starts(ctx, v)).To(Equal([]telem.TimeStamp{10, 20}))
					// last returns the time range of the last domain of v.
					last := func() telem.TimeRange {
						GinkgoHelper()
						c := v.OpenCursor(domain.IterRange(telem.TimeRangeMax))
						Expect(c.SeekLast(ctx)).To(BeTrue())
						tr := c.TimeRange()
						Expect(c.Close()).To(Succeed())
						return tr
					}
					start := 60 * telem.SecondTS
					gA.Publish(ctx)
					Expect(last()).To(Equal(start.Range(61 * telem.SecondTS)))
					gB.Publish(ctx)
					Expect(last()).To(Equal(start.Range(62 * telem.SecondTS)))
				})

				It("Should keep one version for each count that readers hold", func(
					ctx SpecContext,
				) {
					first := db.Snapshot(0, false)
					remove(ctx, 20)
					second := db.Snapshot(0, false)
					Expect(second).To(Equal(uint64(1)))
					remove(ctx, 40)
					Expect(starts(ctx, MustSucceed(db.Version(first)))).
						To(Equal([]telem.TimeStamp{10, 20, 30, 40, 50}))
					Expect(starts(ctx, MustSucceed(db.Version(second)))).
						To(Equal([]telem.TimeStamp{10, 30, 40, 50}))
					db.ReleaseSnapshot(first)
					db.ReleaseSnapshot(second)
				})

				It("Should keep one version for several deletes with no snapshot "+
					"between them", func(ctx SpecContext) {
					deletes := db.Snapshot(0, false)
					remove(ctx, 20)
					remove(ctx, 30)
					remove(ctx, 40)
					Expect(starts(ctx, MustSucceed(db.Version(deletes)))).
						To(Equal([]telem.TimeStamp{10, 20, 30, 40, 50}))
					Expect(db.Version(1)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					Expect(db.Version(2)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					db.ReleaseSnapshot(deletes)
				})

				It("Should keep no version of a delete when no reader holds the "+
					"count before it", func(ctx SpecContext) {
					remove(ctx, 40)
					deletes := db.Snapshot(0, false)
					Expect(deletes).To(Equal(uint64(1)))
					Expect(db.Version(0)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					db.ReleaseSnapshot(deletes)
				})

				It("Should fail for a count that no delete changed since", func() {
					deletes := db.Snapshot(0, false)
					Expect(db.Version(deletes)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					db.ReleaseSnapshot(deletes)
				})

				It("Should keep the version that a reader holds through a garbage "+
					"collection", func(ctx SpecContext) {
					deletes := db.Snapshot(0, false)
					remove(ctx, 40)
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(starts(ctx, MustSucceed(db.Version(deletes)))).
						To(Equal([]telem.TimeStamp{10, 20, 30, 40, 50}))
					db.ReleaseSnapshot(deletes)
				})

				It("Should fail to read a domain of the version that a garbage "+
					"collection removed, and read the domains that it moved", func(
					ctx SpecContext,
				) {
					deletes := db.Snapshot(0, false)
					DeferCleanup(func() { db.ReleaseSnapshot(deletes) })
					remove(ctx, 40)
					v := MustSucceed(db.Version(deletes))
					c := v.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(c.SeekGE(ctx, 40*telem.SecondTS)).To(BeTrue())
					Expect(c.TimeRange()).To(Equal(span(40)))
					Expect(c.OpenReader(ctx)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
					Expect(c.Next()).To(BeTrue())
					Expect(read(ctx, &c)).To(Equal(byte(4)))
					Expect(c.Close()).To(Succeed())
				})
			})
		})
	}
})
