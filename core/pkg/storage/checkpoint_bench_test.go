// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
)

// BenchmarkSetDuringBackup measures how long a write to the key-value store waits,
// alone and while one backup after another is taken. The store holds 100 MB.
func BenchmarkSetDuringBackup(b *testing.B) {
	b.Run("alone", func(b *testing.B) { benchmarkSet(b, false) })
	b.Run("backups", func(b *testing.B) { benchmarkSet(b, true) })
}

func benchmarkSet(b *testing.B, backups bool) {
	b.Helper()
	ctx := b.Context()
	l, err := storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:     b.TempDir(),
		Version:     "0.63.0",
		LogFileSize: LogFileSize,
	})
	if err != nil {
		b.Fatal(err)
	}
	// Random bytes do not compress, so the files of the store are as large as its
	// values.
	value := make([]byte, 100_000)
	if _, err = rand.Read(value); err != nil {
		b.Fatal(err)
	}
	set := func(ctx context.Context, i, size int) error {
		return l.KV.Set(
			ctx,
			binary.BigEndian.AppendUint64(nil, uint64(i)),
			value[:size],
		)
	}
	const stored = 1000
	for i := range stored {
		if err = set(ctx, i, len(value)); err != nil {
			b.Fatal(err)
		}
	}
	backupCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	taken := 0
	go func() {
		for backups && backupCtx.Err() == nil {
			if err := l.WriteBackup(backupCtx, io.Discard); err != nil {
				done <- errors.Skip(err, context.Canceled)
				return
			}
			taken++
		}
		done <- nil
	}()
	var waits []time.Duration
	for i := 0; b.Loop(); i++ {
		start := time.Now()
		if err = set(ctx, stored+i, 1000); err != nil {
			b.Fatal(err)
		}
		waits = append(waits, time.Since(start))
	}
	stop()
	if err = <-done; err != nil {
		b.Fatal(err)
	}
	slices.Sort(waits)
	b.ReportMetric(float64(waits[len(waits)*99/100]), "p99-ns")
	b.ReportMetric(float64(waits[len(waits)-1]), "max-ns")
	b.ReportMetric(float64(taken), "backups")
	if err = l.Close(ctx); err != nil {
		b.Fatal(err)
	}
}
