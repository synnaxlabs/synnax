// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ReadChannels returns the v0.Channels that reads channels from svc.
func ReadChannels(svc *channel.Service) v0.Channels {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []channel.Key,
	) (map[channel.Key]v0.Channel, error) {
		var found []channel.Channel
		if err := svc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			SkipMissingKeys().
			Entries(&found).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		facts, err := channel.IndexFactsOf(ctx, snap, keys)
		if err != nil {
			return nil, err
		}
		return lo.SliceToMap(
			found,
			func(c channel.Channel) (channel.Key, v0.Channel) {
				fact := facts[c.Key()]
				return c.Key(), v0.Channel{
					Name:     c.Name,
					DataType: c.DataType,
					Index:    fact.IsIndex,
					IndexKey: fact.Index,
					Virtual:  c.Virtual,
				}
			},
		), nil
	}
}

// ImportChannels returns the v0.Channels to convert the inline reads of a v0.62 config
// with. Unlike ReadChannels, it knows which index channel timed each channel until the
// upgrade, also when the upgrade removed that index channel. It leaves out a removed
// one
// that timed none of the channels asked for. It is not for a check of a config, since a
// removed channel can take no samples.
func ImportChannels(svc *channel.Service) v0.Channels {
	read := ReadChannels(svc)
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []channel.Key,
	) (map[channel.Key]v0.Channel, error) {
		found, err := read(ctx, snap, keys)
		if err != nil {
			return nil, err
		}
		facts, err := channel.ImportFactsOf(ctx, snap, keys)
		if err != nil {
			return nil, err
		}
		times := make(set.Set[channel.Key])
		for key, fact := range facts {
			if key != fact.Index {
				times.Add(fact.Index)
			}
		}
		for key, fact := range facts {
			ch, ok := found[key]
			if !ok && !times.Contains(key) {
				continue
			}
			if !ok {
				ch = v0.Channel{Name: fact.Name, DataType: telem.TimestampT}
			}
			ch.Index, ch.IndexKey = fact.IsIndex, fact.Index
			found[key] = ch
		}
		return found, nil
	}
}
