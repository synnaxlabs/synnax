// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type channelSet = set.Set[channel.Key]

// copied is a channel here that a policy copies.
type copied struct {
	channel.Channel
	path  channel.Path
	every uint32
	// aggregation is what the copy holds for each group of every samples.
	aggregation telem.Aggregation
}

// newCopied returns c in the detail that its policy asks for. A channel without an
// average or extremes, such as one of text, gives the first sample of each group.
func newCopied(c replication.Copied) copied {
	out := copied{
		Channel: c.Channel, path: c.Path, every: 1,
		aggregation: telem.AggregationDecimate,
	}
	if r, ok := c.Samples.Variant.(replication.ReducedSamples); ok {
		out.every = r.Every
		if reduce.Supports(r.Aggregation, c.DataType) {
			out.aggregation = r.Aggregation
		}
	}
	return out
}

// isReduced reports whether the copy holds other values than samples of c.
func (c copied) isReduced() bool { return c.aggregation != telem.AggregationDecimate }
