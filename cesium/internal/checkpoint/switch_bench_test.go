// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// switchState returns a state of keys clocks, each with four sealed segments and one
// open segment of one pointer each.
func switchState(keys int) *state.Snapshot {
	s := &state.Snapshot{Limits: state.Limits{
		Segments:   uint64(5*keys + 1),
		Alignments: uint64(5*keys + 1),
	}}
	id := uint64(0)
	for k := range keys {
		key := uint32(k + 1)
		segs := make([]state.Segment, 0, 5)
		for i := range 5 {
			id++
			segs = append(segs, state.Segment{
				ID: id, Clock: key, Version: 1, DataType: 1, Sealed: i < 4,
				Length: 64,
				Pointers: state.NewPointers(state.Pointer{
					First:     telem.TimeStamp(100 * i),
					Last:      telem.TimeStamp(100*i + 7),
					Alignment: telem.NewAlignment(uint32(id), 0),
					Length:    64,
					Samples:   8,
				}),
			})
		}
		s.Channels = append(s.Channels, state.NewChannel(key, segs...))
	}
	return s
}

// BenchmarkSwitch measures one switch of the checkpointer at a steady state: the diff
// against the parts of the last head, the head, and the clean, which reads and checks
// the older head because its log exists, as at every switch of a running database. The
// first switch runs before the timer, and so does the file of each log. At the default
// part size, only the state of 100,000 keys has sealed records past it, so only that
// first switch writes parts. At a part size of 1, the first switch of every state moves
// its sealed records to parts.
func BenchmarkSwitch(b *testing.B) {
	for _, partSize := range []int{0, 1} {
		for _, keys := range []int{1_000, 10_000, 100_000} {
			name := fmt.Sprintf("part=%d/keys=%d", partSize, keys)
			b.Run(name, func(b *testing.B) { benchSwitch(b, keys, partSize) })
		}
	}
}

// benchSwitch runs BenchmarkSwitch for a state of keys clocks and a part size of
// partSize, or the default when it is 0.
func benchSwitch(b *testing.B, keys, partSize int) {
	b.Helper()
	stepped := make(chan struct{}, 1)
	fs := xfs.NewMem()
	c, err := checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         1,
		LogSize:    1 << 20,
		PartSize:   partSize,
		OnPrepared: func(uint64, error) {},
		OnFailed: func(generation uint64, err error) {
			b.Errorf("head %d: %v", generation, err)
		},
		Executor: func(f func()) {
			f()
			stepped <- struct{}{}
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(b.Context())
	ran := make(chan struct{})
	go func() {
		c.Run(ctx)
		close(ran)
	}()
	b.Cleanup(func() {
		cancel()
		<-ran
	})
	s, generation := switchState(keys), uint64(1)
	step := func() {
		b.StopTimer()
		f, err := fs.Open(log.Name(generation), os.O_CREATE|os.O_RDWR)
		if err == nil {
			err = f.Close()
		}
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		c.Head(generation, s)
		<-stepped
	}
	step()
	b.ReportAllocs()
	for b.Loop() {
		generation++
		step()
	}
	b.ReportMetric(float64(countParts(b, fs)), "parts")
}

// countParts returns the number of part files in fs.
func countParts(b *testing.B, fs xfs.FS) int {
	b.Helper()
	infos, err := fs.List("")
	if err != nil {
		b.Fatal(err)
	}
	parts := 0
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), ".part") {
			parts++
		}
	}
	return parts
}
