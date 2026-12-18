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
	"fmt"
	"testing"

	"github.com/synnaxlabs/cesium/internal/domain"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// filesDB returns a DB in memory with n domains, each in a data file of its own.
func filesDB(b *testing.B, n int) *domain.DB {
	b.Helper()
	db, err := domain.Open(domain.Config{FS: xfs.NewMem(), FileSize: telem.Byte})
	if err != nil {
		b.Fatal(err)
	}
	for i := range n {
		writeBenchDomain(b, db, telem.TimeStamp(2*i)*telem.SecondTS)
	}
	return db
}

// BenchmarkDeleteFiles deletes one domain from the middle of an index of 10 and 10,000
// domains in memory, each in a data file of its own, which writes the whole index
// again and syncs each data file that it names.
func BenchmarkDeleteFiles(b *testing.B) {
	for _, n := range []int{10, 10_000} {
		b.Run(fmt.Sprintf("files=%d", n), func(b *testing.B) {
			var (
				db   *domain.DB
				next = n
			)
			b.ReportAllocs()
			for b.Loop() {
				if next == n {
					b.StopTimer()
					if db != nil {
						closeBenchDB(b, db)
					}
					db, next = filesDB(b, n), n/2
					b.StartTimer()
				}
				tr := (telem.TimeStamp(2*next) * telem.SecondTS).
					SpanRange(500 * telem.Millisecond)
				if _, err := db.Delete(
					b.Context(),
					tr,
					fixedOffsetAndTimeStamp(0, tr.Start),
					fixedOffsetAndTimeStamp(0, tr.End),
				); err != nil {
					b.Fatal(err)
				}
				next++
			}
			closeBenchDB(b, db)
		})
	}
}
