// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package runtime holds what Arc tasks and calculated channels need to run a compiled
// Arc program: the channels it reads and writes, and its loop budget.
package runtime

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Dependencies describes the channels a compiled Arc program reads from and writes to,
// along with the channel digests needed to execute it.
type Dependencies struct {
	// Reads is the set of channel keys the program reads from, including the index
	// channels of any non-virtual channels it reads.
	Reads set.Set[channel.Key]
	// Writes is the set of channel keys the program writes to, including the index
	// channels of any non-virtual channels it writes.
	Writes set.Set[channel.Key]
	// ChannelDigests holds the key, data type, and index for every channel the program
	// touches.
	ChannelDigests []stlchannels.Digest
	// Groups holds the channels the program writes, grouped by the time they share.
	Groups []stlchannels.Group
	// Names holds the name of every channel the program touches.
	Names map[channel.Key]string
	// Shared holds each channel the program touches whose writers share control: every
	// virtual channel, and each channel of shared concurrency.
	Shared set.Set[channel.Key]
}

func retrieveChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	channelSvc *channel.Service,
	keys []channel.Key,
) ([]channel.Channel, error) {
	channels := make([]channel.Channel, 0, len(keys))
	if err := channelSvc.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	indexes := lo.FilterMap(channels, func(
		ch channel.Channel,
		_ int,
	) (channel.Key, bool) {
		return ch.Index(), !ch.Virtual && ch.Index() != 0
	})
	indexChannels := make([]channel.Channel, 0, len(indexes))
	if err := channelSvc.NewRetrieve().
		Where(channel.MatchKeys(indexes...)).
		Entries(&indexChannels).Exec(ctx, snap); err != nil {
		return nil, err
	}
	return slices.Concat(channels, indexChannels), nil
}

// programChannels returns the channels that the nodes of prog read, and those that its
// nodes and authorities write.
func programChannels(prog arc.Program) (reads, writes set.Set[channel.Key]) {
	reads, writes = make(set.Set[channel.Key]), make(set.Set[channel.Key])
	for _, n := range prog.Nodes {
		for key := range n.Channels.Read {
			reads.Add(channel.Key(key))
		}
		for key := range n.Channels.Write {
			writes.Add(channel.Key(key))
		}
	}
	for key := range prog.Authorities.Channels {
		writes.Add(channel.Key(key))
	}
	return reads, writes
}

// RetrieveDataTypes returns the data type in snap of each channel that prog reads or
// writes, by key. It leaves out a channel that does not exist.
func RetrieveDataTypes(
	ctx context.Context,
	snap gorp.Snapshot,
	channelSvc *channel.Service,
	prog arc.Program,
) (map[channel.Key]telem.DataType, error) {
	reads, writes := programChannels(prog)
	var channels []channel.Channel
	if err := channelSvc.NewRetrieve().
		Where(channel.MatchKeys(slices.Concat(reads.Slice(), writes.Slice())...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	types := make(map[channel.Key]telem.DataType, len(channels))
	for _, ch := range channels {
		types[ch.Key()] = ch.DataType
	}
	return types, nil
}

// NewDependencies derives the read/write channel sets and digests for a compiled
// program. Non-virtual channels pull in their index channels so the executor can align
// samples. It looks up channels in snap, and returns an error if any referenced channel
// cannot be retrieved.
func NewDependencies(
	ctx context.Context,
	snap gorp.Snapshot,
	channelSvc *channel.Service,
	prog arc.Program,
) (Dependencies, error) {
	reads, writes := programChannels(prog)
	channels, err := retrieveChannels(
		ctx,
		snap,
		channelSvc,
		slices.Concat(reads.Slice(), writes.Slice()),
	)
	if err != nil {
		return Dependencies{}, err
	}
	channelDigests := make([]stlchannels.Digest, 0, len(channels))
	names := make(map[channel.Key]string, len(channels))
	shared := make(set.Set[channel.Key])
	for _, ch := range channels {
		names[ch.Key()] = ch.Name
		if ch.Virtual || ch.Concurrency == control.ConcurrencyShared {
			shared.Add(ch.Key())
		}
		channelDigests = append(channelDigests, stlchannels.Digest{
			Key:      uint32(ch.Key()),
			Name:     ch.Name,
			DataType: ch.DataType,
			Index:    uint32(ch.Index()),
			Virtual:  ch.Virtual,
		})
		if reads.Contains(ch.Key()) && ch.Index() != 0 {
			reads.Add(ch.Index())
		}
		if writes.Contains(ch.Key()) && ch.Index() != 0 {
			writes.Add(ch.Index())
		}
	}
	channelDigests = lo.Uniq(channelDigests)
	outputs := make(set.Set[uint32], len(writes))
	for key := range writes {
		outputs.Add(uint32(key))
	}
	return Dependencies{
		Reads:          reads,
		Writes:         writes,
		ChannelDigests: channelDigests,
		Groups:         stlchannels.NewGroups(channelDigests, outputs, prog.TimeGroups),
		Names:          names,
		Shared:         shared,
	}, nil
}
