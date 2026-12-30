// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
)

// WithRecords returns a Channel of the key of ch with the segments of ch that no part
// holds and records, the live records of its parts. It keeps the cuts, the part range,
// and the kills of ch.
func WithRecords(ch *state.Channel, records []state.Segment) *state.Channel {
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
