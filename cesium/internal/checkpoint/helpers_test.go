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

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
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
