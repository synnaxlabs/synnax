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
	"cmp"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// readParts returns a cache of the parts that h names in fs, with their index, where s
// is the state that checkpoint.Read returns with h.
func readParts(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
) (*checkpoint.Cache, *checkpoint.Index) {
	GinkgoHelper()
	x := checkpoint.NewIndex(h, s)
	return MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         h.DB,
		LogSize:    logSize,
		OnPrepared: func(uint64, error) {},
		OnFailed:   noFailure,
		Executor:   goExec,
		Parts:      x,
	})).Cache(), x
}

// loadParts adds to s, the state that checkpoint.Read returns with h, the segments of
// its live records in the parts that h names, and returns the index of the parts.
func loadParts(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
) *checkpoint.Index {
	GinkgoHelper()
	cache, x := readParts(fs, h, s)
	for i, ch := range s.Channels {
		if ch.Oldest == 0 {
			continue
		}
		kills := slices.DeleteFunc(
			slices.Clone(s.Kills),
			func(k state.Kill) bool { return k.Key != ch.Key },
		)
		s.Channels[i] = withRecords(ch, MustSucceed(
			partRecords(cache, ch.Key, x.Parts(), ch.Oldest, ch.Newest, kills),
		))
	}
	return x
}

// partRecords returns the live records of key in parts, from part oldest to part
// newest, with kills, in rising order of identity, each tagged with its part. It reads
// each part whole, and returns the errors of Scan.
func partRecords(
	cache *checkpoint.Cache,
	key uint32,
	parts []state.Part,
	oldest, newest uint64,
	kills []state.Kill,
) ([]state.Segment, error) {
	var out []state.Segment
	for _, p := range parts {
		if p.ID < oldest || p.ID > newest {
			continue
		}
		if err := cache.Scan(
			p,
			func(k uint32) ([]state.Kill, bool) { return kills, k == key },
			func(_ uint32, seg state.Segment) {
				seg.Part = p.ID
				out = append(out, seg)
			},
		); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// withRecords returns a Channel of the key of ch with the segments of ch that no part
// holds and records, the live records of its parts. It keeps the cuts, the part range,
// and the kills of ch.
func withRecords(ch *state.Channel, records []state.Segment) *state.Channel {
	segs := make([]state.Segment, 0, ch.Len()+len(records))
	for seg := range ch.All() {
		if seg.Part == 0 {
			segs = append(segs, *seg)
		}
	}
	segs = append(segs, records...)
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	out := state.NewChannel(ch.Key, segs...)
	out.Cuts, out.Kills = ch.Cuts, ch.Kills
	out.Oldest, out.Newest, out.Parts = ch.Oldest, ch.Newest, ch.Parts
	return out
}

// scanParts reads each part that h names in fs, and adds to s, the state that
// checkpoint.Read returns with h, every live record of the parts, also one that the
// part ranges of the head miss. It returns the part that holds each record, by the
// identity of its segment, and the error of the first part that it cannot read.
func scanParts(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
) (map[uint64]uint64, error) {
	x := checkpoint.NewIndex(h, s)
	owner, err := checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         h.DB,
		LogSize:    logSize,
		OnPrepared: func(uint64, error) {},
		OnFailed:   noFailure,
		Executor:   goExec,
		Parts:      x,
	})
	if err != nil {
		return nil, err
	}
	kills := make(map[uint32][]state.Kill)
	for _, k := range s.Kills {
		kills[k.Key] = append(kills[k.Key], k)
	}
	var (
		held    = make(map[uint64]uint64)
		records = make(map[uint32][]state.Segment)
	)
	for _, p := range x.Parts() {
		if err = owner.Cache().Scan(
			p,
			func(key uint32) ([]state.Kill, bool) { return kills[key], true },
			func(key uint32, seg state.Segment) {
				held[seg.ID] = p.ID
				records[key] = append(records[key], seg)
			},
		); err != nil {
			return nil, err
		}
	}
	for i, ch := range s.Channels {
		s.Channels[i] = withRecords(ch, records[ch.Key])
		delete(records, ch.Key)
	}
	for key, segs := range records {
		s.Channels = append(s.Channels, withRecords(state.NewChannel(key), segs))
	}
	slices.SortFunc(s.Channels, func(a, b *state.Channel) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return held, nil
}

// failSync makes the sync number n of each file whose name match accepts, counted over
// all its opens, fail with errSync.
func failSync(fs *Interceptor, match func(name string) bool, n int) {
	GinkgoHelper()
	var (
		mu    sync.Mutex
		syncs = map[string]int{}
	)
	fs.Add(
		func(c *Call) bool { return c.Op == OpSync && match(c.Path) },
		func(c *Call, next func() error) error {
			mu.Lock()
			syncs[c.Path]++
			fails := syncs[c.Path] == n
			mu.Unlock()
			if fails {
				return errSync
			}
			return next()
		},
	)
}

// isFile returns a function that accepts name alone.
func isFile(name string) func(string) bool {
	return func(other string) bool { return other == name }
}
