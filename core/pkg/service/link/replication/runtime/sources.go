// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/x/telem"
)

// detail is in what detail a copy gets the samples of its channel. The zero detail is
// every sample.
type detail struct {
	// reduced has a rate of zero for a copy of every sample.
	reduced replication.ReducedSamples
	// slot is the length of the slots that reduced gives.
	slot slot.Slot
}

func newDetail(samples replication.Samples) detail {
	reduced, ok := samples.Variant.(replication.ReducedSamples)
	slot, fits := replication.SlotOf(samples)
	if !ok || !fits {
		return detail{}
	}
	return detail{reduced: reduced, slot: slot}
}

// samples returns the samples of a policy with d.
func (d detail) samples() replication.Samples {
	if d.slot == 0 {
		return replication.Samples{Variant: replication.AllSamples{}}
	}
	return replication.Samples{Variant: d.reduced}
}

// aggregation returns what the copy holds of each slot.
func (d detail) aggregation() telem.Aggregation {
	if d.slot == 0 {
		return telem.AggregationDecimate
	}
	return d.reduced.Aggregation
}

// isSame reports whether d and other give a copy the same samples.
func (d detail) isSame(other detail) bool {
	return d.slot == other.slot && d.aggregation() == other.aggregation()
}

// mark returns origin, that of the copy, as it must be before the copy gets samples in
// the detail d. It only takes away from what origin says that the copy holds.
func (d detail) mark(origin channel.Origin) channel.Origin {
	if d.slot == 0 {
		return origin
	}
	if origin.Rate == nil || d.reduced.Rate < *origin.Rate {
		origin.Rate = new(d.reduced.Rate)
	}
	if d.reduced.Aggregation != telem.AggregationDecimate {
		origin.Reduced = true
	}
	return origin
}

// isWhole reports whether no policy ever gave the copy with origin less than every
// sample of its channel. What the copy holds can be whole without it.
func isWhole(origin channel.Origin) bool {
	return origin.Rate == nil && !origin.Reduced
}

// copied is a channel here that a policy copies.
type copied struct {
	channel.Channel
	detail
	path channel.Path
}

// newCopied returns c in the detail that its policy asks for. A channel without an
// average or extremes, such as one of text, gives the first sample of each slot.
func newCopied(c replication.Copied) copied {
	samples := c.Samples
	if r, ok := samples.Variant.(replication.ReducedSamples); ok &&
		!reduce.Supports(r.Aggregation, c.DataType) {
		r.Aggregation = telem.AggregationDecimate
		samples.Variant = r
	}
	return copied{Channel: c.Channel, path: c.Path, detail: newDetail(samples)}
}
