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

var _ = Describe("Errors", func() {
	Describe("Range write conflict", func() {
		It("Should name the range of a writer that overlaps stored data", func(
			ctx SpecContext,
		) {
			db := MustOpen(domain.Open(domain.Config{
				FS:              FileSystems["memFS"](),
				Instrumentation: PanicLogger(),
			}))
			writeDomain(
				ctx,
				db,
				(2 * telem.SecondTS).SpanRange(4*telem.Second),
				[]byte{1, 2, 3, 4},
			)
			Expect(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 5 * telem.SecondTS,
				End:   8 * telem.SecondTS,
			})).Error().To(MatchError(Equal("cannot open writer because there is already data in the writer's time range: write for range 1970-01-01T00:00:05Z - :08 (3s) overlaps with existing data occupying time range 1970-01-01T00:00:02Z - :06 (4s) for a time span of 1s: write overlaps with existing data in database: validation error")))
		})
	})
	Describe("NewPointWriteConflictError", func() {
		It("Should correctly format a point overlap error", func() {
			existingTr := (telem.SecondTS * 2).SpanRange(4 * telem.Second)
			point := (2 * telem.SecondTS).Add(1 * telem.Second)
			Expect(domain.NewPointWriteConflictError(point, existingTr)).To(MatchError(
				Equal(
					"1970-01-01T00:00:03Z overlaps with existing data occupying time range 1970-01-01T00:00:02Z - :06 (4s). Timestamp occurs 1s after the start and 3s before the end of the range: write overlaps with existing data in database: validation error",
				),
			),
			)
		})
	})
})
