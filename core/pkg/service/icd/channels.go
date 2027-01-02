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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/telem"
)

// ReadChannels returns the v0.Channels that reads channels from svc.
func ReadChannels(svc *channel.Service) v0.Channels {
	return readChannels(svc, channel.IndexFactsOf)
}

// ImportChannels returns the v0.Channels to convert the inline reads of a v0.62 config
// with. Unlike ReadChannels, it knows which index channel timed each channel until the
// upgrade, and returns each index channel that the upgrade removed. It is not for a
// check of a config, since a removed channel can take no samples.
func ImportChannels(svc *channel.Service) v0.Channels {
	return readChannels(svc, channel.ImportFactsOf)
}

// readChannels returns the v0.Channels of the records of svc and of factsOf. A channel
// that has a fact and no record is a removed one.
func readChannels(
	svc *channel.Service,
	factsOf func(
		context.Context, gorp.Snapshot, channel.Keys,
	) (map[channel.Key]channel.IndexFact, error),
) v0.Channels {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []channel.Key,
	) (map[channel.Key]v0.Channel, error) {
		var records []channel.Channel
		if err := svc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			SkipMissingKeys().
			Entries(&records).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		facts, err := factsOf(ctx, snap, keys)
		if err != nil {
			return nil, err
		}
		found := make(map[channel.Key]v0.Channel, len(facts))
		for key, fact := range facts {
			found[key] = v0.Channel{
				Name:     fact.Handle,
				DataType: telem.TimestampT,
				Index:    fact.IsIndex,
				IndexKey: fact.Index,
				Removed:  true,
			}
		}
		for _, c := range records {
			ch := found[c.Key()]
			ch.Name, ch.DataType, ch.Virtual = c.Handle, c.DataType, c.Virtual
			ch.Removed = false
			found[c.Key()] = ch
		}
		return found, nil
	}
}
