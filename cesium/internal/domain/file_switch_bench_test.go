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

// BenchmarkFileSwitch writes and commits 8 bytes to a writer whose file each commit
// fills, so each commit moves the writer to a new file.
func BenchmarkFileSwitch(b *testing.B) {
	b.Run("mem", func(b *testing.B) {
		benchFileSwitch(b, func() xfs.FS { return xfs.NewMem() })
	})
	b.Run("os", func(b *testing.B) {
		benchFileSwitch(b, func() xfs.FS {
			fsys, err := xfs.Default.Sub(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			return fsys
		})
	})
}

func benchFileSwitch(b *testing.B, newFS func() xfs.FS) {
	b.Helper()
	// switches is how many files each DB gets, below the 65,535 that a DB can hold.
	const switches = 10_000
	var (
		db   *domain.DB
		w    *domain.Writer
		data = make([]byte, 8)
		n    = 0
	)
	shut := func() {
		if err := w.Close(); err != nil {
			b.Fatal(err)
		}
		closeBenchDB(b, db)
	}
	open := func() {
		var err error
		if db, err = domain.Open(domain.Config{
			FS:       newFS(),
			FileSize: 1 * telem.Byte,
		}); err != nil {
			b.Fatal(err)
		}
		if w, err = db.OpenWriter(b.Context(), domain.WriterConfig{
			Start: 1 * telem.SecondTS,
		}); err != nil {
			b.Fatal(err)
		}
		n = 0
	}
	open()
	b.ReportAllocs()
	for b.Loop() {
		if n == switches {
			b.StopTimer()
			shut()
			open()
			b.StartTimer()
		}
		n++
		if _, err := w.Write(data); err != nil {
			b.Fatal(err)
		}
		end := telem.TimeStamp(n+1) * telem.SecondTS
		if err := w.CommitPrefix(b.Context(), end, w.Len(), nil); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	shut()
}
