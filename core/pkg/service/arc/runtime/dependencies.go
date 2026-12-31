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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Dependencies describes the channels a compiled Arc program reads from and writes to,
// along with the channel digests needed to execute it.
type Dependencies struct {
	// Reads is the set of channel keys the program reads from.
	Reads set.Set[channel.Key]
	// Writes is the set of channel keys the program writes to.
	Writes set.Set[channel.Key]
	// ChannelDigests holds what the runtime needs to know of every channel the program
	// touches.
	ChannelDigests []stlchannels.Digest
	// Groups holds the channels the program writes, grouped by the time they share.
	Groups []stlchannels.Group
	// Names holds the name of every channel the program touches.
	Names map[channel.Key]string
	// Shared holds each channel the program touches whose writers share control: every
	// virtual channel, and each channel of shared concurrency.
	Shared set.Set[channel.Key]
	// Units holds the key of the unit that the program takes each channel in.
	Units map[channel.Key]uint16
	// WriteUnits holds the entries of Units that a writer of the program names: those
	// of the written channels that have a unit. Nobody knows the unit of the samples of
	// a channel with none, so the Core refuses a first one while the writer is open.
	WriteUnits map[channel.Key]uint16
	// LaterUnits holds the entries of Units that are not the first unit of the channel.
	LaterUnits map[channel.Key]uint16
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
// writes, by key, in the unit that units names for it. It leaves out a channel that
// does not exist.
func RetrieveDataTypes(
	ctx context.Context,
	snap gorp.Snapshot,
	channelSvc *channel.Service,
	prog arc.Program,
	units ...channel.UnitUse,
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
		unit, _ := channel.UnitOf(ch, units)
		types[ch.Key()] = channel.DataTypeIn(ch, unit)
	}
	return types, nil
}

// NewDependencies derives the read/write channel sets and digests for a compiled
// program that takes its channels in units, as channel.UnitOf reads them. It looks up
// channels in snap, and returns an error if any referenced channel cannot be retrieved.
func NewDependencies(
	ctx context.Context,
	snap gorp.Snapshot,
	channelSvc *channel.Service,
	prog arc.Program,
	units ...channel.UnitUse,
) (Dependencies, error) {
	reads, writes := programChannels(prog)
	keys := lo.Uniq(slices.Concat(reads.Slice(), writes.Slice()))
	channels := make([]channel.Channel, 0, len(keys))
	if err := channelSvc.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return Dependencies{}, err
	}
	channelDigests := make([]stlchannels.Digest, 0, len(channels))
	names := make(map[channel.Key]string, len(channels))
	shared := make(set.Set[channel.Key])
	unitKeys := make(map[channel.Key]uint16, len(channels))
	writeUnits := make(map[channel.Key]uint16, len(writes))
	laterUnits := make(map[channel.Key]uint16)
	for _, ch := range channels {
		unit, _ := channel.UnitOf(ch, units)
		unitKeys[ch.Key()] = uint16(unit)
		first := channel.IsFirstUnit(ch, unit)
		if !first {
			laterUnits[ch.Key()] = uint16(unit)
		}
		// A channel with no unit is not named, so that it can get its first one.
		named := !first || unit != channel.UnlabeledUnit || ch.Units[unit] != ""
		if named && writes.Contains(ch.Key()) {
			writeUnits[ch.Key()] = uint16(unit)
		}
		names[ch.Key()] = ch.Handle
		if ch.Virtual {
			shared.Add(ch.Key())
		}
		channelDigests = append(channelDigests, stlchannels.Digest{
			Key:      uint32(ch.Key()),
			Name:     ch.Handle,
			DataType: channel.DataTypeIn(ch, unit),
			Virtual:  ch.Virtual,
		})
	}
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
		Units:          unitKeys,
		WriteUnits:     writeUnits,
		LaterUnits:     laterUnits,
	}, nil
}
