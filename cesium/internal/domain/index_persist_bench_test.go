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
	"testing"

	"github.com/synnaxlabs/cesium/internal/domain"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkBackfill writes one domain into a gap in the middle of an index of 100,000
// domains on the OS file system, which writes the index again from that domain on.
func BenchmarkBackfill(b *testing.B) {
	const n = 100_000
	fsys, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	db, err := domain.Open(domain.Config{FS: fsys})
	if err != nil {
		b.Fatal(err)
	}
	defer closeBenchDB(b, db)
	for i := range n {
		writeBenchDomain(b, db, telem.TimeStamp(2*i)*telem.SecondTS)
	}
	gap := n / 2
	b.ReportAllocs()
	for b.Loop() {
		if gap == n {
			b.Fatal("the index has no gap left to backfill")
		}
		writeBenchDomain(b, db, telem.TimeStamp(2*gap+1)*telem.SecondTS)
		gap++
	}
}

// BenchmarkCommit commits a writer again and again after an index of 100,000 domains on
// the OS file system, which writes the last pointer of the index each time.
func BenchmarkCommit(b *testing.B) {
	const n = 100_000
	fsys, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	db, err := domain.Open(domain.Config{FS: fsys})
	if err != nil {
		b.Fatal(err)
	}
	defer closeBenchDB(b, db)
	for i := range n {
		writeBenchDomain(b, db, telem.TimeStamp(2*i)*telem.SecondTS)
	}
	start := telem.TimeStamp(2*n) * telem.SecondTS
	w, err := db.OpenWriter(b.Context(), domain.WriterConfig{
		Start:            start,
		EnableAutoCommit: new(false),
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := w.Close(); err != nil {
			b.Error(err)
		}
	}()
	end := start
	b.ReportAllocs()
	for b.Loop() {
		if _, err := w.Write([]byte{1}); err != nil {
			b.Fatal(err)
		}
		end += telem.SecondTS
		if err := w.CommitPrefix(b.Context(), end, w.Len(), nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkDelete deletes one domain from the middle of an index of 100,000 domains on
// the OS file system, which writes the index again from that domain on.
func BenchmarkDelete(b *testing.B) {
	const n = 100_000
	fsys, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	db, err := domain.Open(domain.Config{FS: fsys})
	if err != nil {
		b.Fatal(err)
	}
	defer closeBenchDB(b, db)
	for i := range n {
		writeBenchDomain(b, db, telem.TimeStamp(2*i)*telem.SecondTS)
	}
	next := n / 2
	b.ReportAllocs()
	for b.Loop() {
		if next == n {
			b.Fatal("the index has no domain left to delete")
		}
		start := telem.TimeStamp(2*next) * telem.SecondTS
		tr := start.SpanRange(500 * telem.Millisecond)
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
}
