// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// BenchmarkCommitParts commits one frame per iteration after the last stamp of keys
// whose older records parts hold. With ahead, each part also holds a key whose clock is
// far ahead, so the stamps of each part reach past the commit. With reopened, the
// database opens again after the parts, so no part is in its cache.
func BenchmarkCommitParts(b *testing.B) {
	for _, parts := range []int{0, 1, 10, 100} {
		for _, c := range []struct{ ahead, reopened bool }{
			{},
			{ahead: true},
			{ahead: true, reopened: true},
		} {
			if parts == 0 && c.ahead {
				continue
			}
			b.Run(
				fmt.Sprintf(
					"parts=%d/ahead=%t/reopened=%t",
					parts,
					c.ahead,
					c.reopened,
				),
				func(b *testing.B) {
					benchmarkCommitParts(b, 32, parts, c.ahead, c.reopened)
				},
			)
		}
	}
}

// partsKeys returns the key of an index from key first and the keys of channels data
// channels after it.
func partsKeys(first cesium.ChannelKey, channels int) []cesium.ChannelKey {
	keys := make([]cesium.ChannelKey, channels+1)
	for i := range keys {
		keys[i] = first + cesium.ChannelKey(i)
	}
	return keys
}

func benchmarkCommitParts(
	b *testing.B,
	channels, parts int,
	ahead, reopened bool,
) {
	b.Helper()
	const samples = 10
	ctx, fs := b.Context(), xfs.NewMem()
	clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	db, stop := runPartsDB(b, ctx, fs, clock, telem.Byte)
	defer func() { stop() }()
	keys := partsKeys(1, channels)
	far := partsKeys(1000, 1)
	// A head parts the stretch before the last one, so the last switch has no stretch.
	for i := range parts {
		writePartsStretch(b, ctx, db, keys, i*samples, samples)
		if ahead {
			writePartsStretch(b, ctx, db, far, 1_000_000_000+i*samples, samples)
		}
		clock.Advance(25 * time.Hour)
		waitFor(b, fs, fmt.Sprintf("%016x.head", i+2))
	}
	if parts > 0 {
		clock.Advance(25 * time.Hour)
		waitFor(b, fs, fmt.Sprintf("%016x.head", parts+2))
	}
	if reopened {
		stop()
		db, stop = runPartsDB(b, ctx, fs, clock, telem.Byte)
	}
	start := telem.TimeStamp(parts*samples+10) * telem.SecondTS
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys, Clock: keys[0], Start: start, Types: partsTypes(keys),
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	stamps, values := make([]telem.TimeStamp, samples), make([]int64, samples)
	b.ReportAllocs()
	for b.Loop() {
		for i := range stamps {
			start += telem.TimeStamp(telem.Microsecond)
			stamps[i] = start
		}
		writeAndCommit(b, w, partsFrame(keys, stamps, values))
	}
	b.StopTimer()
	if err := w.Close(ctx); err != nil {
		b.Fatal(err)
	}
}
