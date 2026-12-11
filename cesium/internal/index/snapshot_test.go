// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// iteratorSource is a source of the domains of db that is not a *domain.DB.
type iteratorSource struct{ db *domain.DB }

func (s iteratorSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	return domain.NewCursor(s.db.OpenIterator(cfg), cfg.Bounds)
}

var _ = Describe("Snapshot", func() {
	for fsName, openFS := range FileSystems {
		Describe("FS:"+fsName, func() {
			var (
				db  *domain.DB
				idx *index.Domain
				// at is the time range of the stamps that the specs write first.
				at = (10 * telem.SecondTS).Range(14*telem.SecondTS + 1)
			)
			BeforeEach(func(ctx SpecContext) {
				// Each write of the stamps fills a file of its own, and the DB collects
				// any deleted bytes.
				db = MustOpen(domain.Open(domain.Config{
					FS:              openFS(),
					FileSize:        40 * telem.Byte,
					GCThreshold:     math.SmallestNonzeroFloat32,
					Instrumentation: PanicLogger(),
				}))
				idx = &index.Domain{DB: db}
				Expect(testutil.WriteDomain(
					ctx,
					db,
					at,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14).Data,
				)).To(Succeed())
			})
			// rewrite deletes the stamps and writes the stamps from 10 s to 18 s, 2 s
			// apart, in their place.
			rewrite := func(ctx context.Context) {
				GinkgoHelper()
				MustSucceed(db.Delete(ctx, at, fixedOffset(0), fixedOffset(40)))
				Expect(testutil.WriteDomain(
					ctx,
					db,
					(10 * telem.SecondTS).Range(18*telem.SecondTS+1),
					telem.NewSeriesSecondsTSV(10, 12, 14, 16, 18).Data,
				)).To(Succeed())
			}

			Describe("Deletes", func() {
				It("Should count each delete of the index", func(ctx SpecContext) {
					Expect(idx.Deletes()).To(BeZero())
					rewrite(ctx)
					Expect(idx.Deletes()).To(Equal(uint64(1)))
				})

				It("Should return zero for an index whose DB is another source", func(
					ctx SpecContext,
				) {
					other := &index.Domain{DB: iteratorSource{db: db}}
					rewrite(ctx)
					Expect(other.Deletes()).To(BeZero())
				})
			})

			Describe("Snapshot", func() {
				It("Should give the stamps of the index as it was at the snapshot, "+
					"after a delete and a write", func(ctx SpecContext) {
					var s index.Snapshot
					Expect(idx.Snapshot(&s, at)).To(BeTrue())
					rewrite(ctx)
					Expect(s.Deletes()).To(BeZero())
					Expect(s.Domain().Stamp(
						ctx,
						10*telem.SecondTS,
						2,
						index.MustBeContinuous,
					)).To(Equal(index.Exactly(12 * telem.SecondTS)))
					Expect(idx.Stamp(
						ctx,
						10*telem.SecondTS,
						2,
						index.MustBeContinuous,
					)).To(Equal(index.Exactly(14 * telem.SecondTS)))
				})

				It("Should fail a lookup of the snapshot once garbage collection "+
					"removed its stamps", func(ctx SpecContext) {
					var s index.Snapshot
					Expect(idx.Snapshot(&s, at)).To(BeTrue())
					rewrite(ctx)
					Expect(db.GarbageCollect(ctx)).To(Succeed())
					Expect(s.Domain().Stamp(
						ctx,
						10*telem.SecondTS,
						2,
						index.MustBeContinuous,
					)).Error().To(MatchError(domain.ErrDeletedDuringRead))
				})

				It("Should return false, and leave the snapshot as it was, for an "+
					"index whose DB is another source", func(ctx SpecContext) {
					var s index.Snapshot
					Expect(idx.Snapshot(&s, at)).To(BeTrue())
					rewrite(ctx)
					other := &index.Domain{DB: iteratorSource{db: db}}
					Expect(other.Snapshot(&s, at)).To(BeFalse())
					Expect(s.Domain().Stamp(
						ctx,
						10*telem.SecondTS,
						2,
						index.MustBeContinuous,
					)).To(Equal(index.Exactly(12 * telem.SecondTS)))
				})
			})
		})
	}
})
