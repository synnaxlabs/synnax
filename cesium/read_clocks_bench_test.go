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

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// movedShape is how BenchmarkReadMovedKey writes its key.
type movedShape struct {
	name string
	// stretches is the number of writers that write the key, one after the other.
	stretches int
	// gaps puts a stamp of another key between the stretches.
	gaps bool
	// moves puts each stretch on the other of two clocks. It needs gaps.
	moves bool
}

const (
	movedSamples = 65 * 1024
	movedKey     = cesium.ChannelKey(1)
)

// BenchmarkReadMovedKey reads every sample of a key on the pointer log: written in one
// stretch on one clock (clocks=1); in 65 stretches on one clock, back to back
// (stretches=65) or with a stamp of another key between each (gaps=64); in two
// stretches on two clocks (clocks=2); or in 65 stretches with a move to the other of
// two clocks between each (jumps=64).
func BenchmarkReadMovedKey(b *testing.B) {
	for _, fs := range []string{"mem", "disk"} {
		for _, shape := range []movedShape{
			{name: "clocks=1", stretches: 1},
			{name: "stretches=65", stretches: 65},
			{name: "gaps=64", stretches: 65, gaps: true},
			{name: "clocks=2", stretches: 2, gaps: true, moves: true},
			{name: "jumps=64", stretches: 65, gaps: true, moves: true},
		} {
			b.Run(fmt.Sprintf("fs=%s/%s", fs, shape.name), func(b *testing.B) {
				lease := &clockLease{}
				db := openBenchDB(
					b,
					fs == "mem",
					layout(true, cesium.WithClockKeys(lease.take))...,
				)
				want := writeMovedKey(b, db, shape)
				clocks := 1
				if shape.moves {
					clocks = 2
				}
				if lease.taken != clocks {
					b.Fatalf("the key is on %d clocks, want %d", lease.taken, clocks)
				}
				b.ReportAllocs()
				for b.Loop() {
					fr, err := db.Read(b.Context(), telem.TimeRangeMax, movedKey)
					if err != nil {
						b.Fatal(err)
					}
					if got := fr.Get(movedKey).Len(); got != want {
						b.Fatalf("read %d samples, want %d", got, want)
					}
				}
			})
		}
	}
}

// writeMovedKey writes movedKey in shape and returns the number of its samples. Each
// stretch holds a key that stays on one clock. That key alone writes the stamp of a
// gap, so its clock has the latest stamp, and the open of the stretch continues it.
func writeMovedKey(b *testing.B, db *cesium.DB, shape movedShape) int64 {
	b.Helper()
	const index, onFirst, onSecond = 2, 3, 4
	if err := db.CreateChannel(
		b.Context(),
		cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: movedKey, Index: index, DataType: telem.Float32T},
		cesium.Channel{Key: onFirst, Index: index, DataType: telem.Float32T},
		cesium.Channel{Key: onSecond, Index: index, DataType: telem.Float32T},
	); err != nil {
		b.Fatal(err)
	}
	var (
		per  = movedSamples / shape.stretches
		next = telem.SecondTS
	)
	for s := range shape.stretches {
		stays := cesium.ChannelKey(onFirst)
		if shape.moves && s%2 == 1 {
			stays = onSecond
		}
		if shape.gaps && s > 0 {
			next = writeBenchGroup(b, db, next, 1, stays)
		}
		next = writeBenchGroup(b, db, next, per, movedKey, stays)
	}
	return int64(per * shape.stretches)
}

// writeBenchGroup writes count samples one millisecond apart from start to each of keys
// on the clock that the open picks, and returns the stamp after the last one.
func writeBenchGroup(
	b *testing.B,
	db *cesium.DB,
	start telem.TimeStamp,
	count int,
	keys ...cesium.ChannelKey,
) telem.TimeStamp {
	b.Helper()
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: keys}},
		Start:  start,
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	stamps := make([]telem.TimeStamp, count)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*telem.MillisecondTS
	}
	series := make([]telem.Series, 0, 1+len(keys))
	series = append(series, telem.NewSeriesV(stamps...))
	for range keys {
		series = append(series, telem.NewSeriesV(make([]float32, count)...))
	}
	if _, _, err = w.Write(
		b.Context(),
		telem.MultiFrame(append(w.Clocks(), keys...), series),
		nil,
	); err != nil {
		b.Fatal(err)
	}
	if _, _, err = w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err = w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	return stamps[count-1] + telem.MillisecondTS
}
