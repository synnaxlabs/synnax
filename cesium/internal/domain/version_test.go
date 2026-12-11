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

			Describe("Version", func() {
				It("Should move a cursor over the domains as they were before the "+
					"delete that kept them, at their positions then", func(
					ctx SpecContext,
				) {
					deletes := db.Snapshot()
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

				It("Should keep one version for each delete since a snapshot", func(
					ctx SpecContext,
				) {
					first := db.Snapshot()
					remove(ctx, 20)
					second := db.Snapshot()
					Expect(second).To(Equal(uint64(1)))
					remove(ctx, 40)
					starts := func(v *domain.Version) []telem.TimeStamp {
						GinkgoHelper()
						c := v.OpenCursor(domain.IterRange(telem.TimeRangeMax))
						var starts []telem.TimeStamp
						for ok := c.SeekFirst(ctx); ok; ok = c.Next() {
							starts = append(starts, c.TimeRange().Start)
						}
						Expect(c.Close()).To(Succeed())
						return starts
					}
					Expect(starts(MustSucceed(db.Version(first)))).To(Equal(
						[]telem.TimeStamp{
							10 * telem.SecondTS,
							20 * telem.SecondTS,
							30 * telem.SecondTS,
							40 * telem.SecondTS,
							50 * telem.SecondTS,
						},
					))
					Expect(starts(MustSucceed(db.Version(second)))).To(Equal(
						[]telem.TimeStamp{
							10 * telem.SecondTS,
							30 * telem.SecondTS,
							40 * telem.SecondTS,
							50 * telem.SecondTS,
						},
					))
				})

				It("Should keep no version of a delete before the first snapshot",
					func(ctx SpecContext) {
						remove(ctx, 40)
						Expect(db.Snapshot()).To(Equal(uint64(1)))
						Expect(db.Version(0)).Error().
							To(MatchError(domain.ErrDeletedDuringRead))
					})

				It("Should fail for a count that no delete changed since", func() {
					Expect(db.Version(db.Snapshot())).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
				})

				It("Should drop each version at a garbage collection", func(
					ctx SpecContext,
				) {
					deletes := db.Snapshot()
					remove(ctx, 40)
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(db.Version(deletes)).Error().
						To(MatchError(domain.ErrDeletedDuringRead))
				})

				It("Should fail to read a domain of the version that a garbage "+
					"collection removed, and read the domains that it moved", func(
					ctx SpecContext,
				) {
					deletes := db.Snapshot()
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
