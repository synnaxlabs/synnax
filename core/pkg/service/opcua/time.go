// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
)

// readEntry is the part of a read channel that timeEntry reads.
type readEntry struct {
	channel  channel.Key
	disabled bool
}

// timeEntry returns the position of the entry that gives the time of every other
// entry, or -1 when none does. That entry is enabled, its channel is an index channel,
// and every other enabled entry whose channel stores data is a data channel of that
// index. At least one such entry must exist.
func timeEntry(entries []readEntry, records map[channel.Key]channel.Channel) int {
	for i, e := range entries {
		idx, ok := records[e.channel]
		if e.disabled || !ok || !idx.IsIndex {
			continue
		}
		timed := 0
		for j, o := range entries {
			ch, ok := records[o.channel]
			if j == i || o.disabled || !ok || ch.Virtual {
				continue
			}
			if ch.IsIndex || ch.Index() != idx.Key() {
				return -1
			}
			timed++
		}
		if timed > 0 {
			return i
		}
		return -1
	}
	return -1
}

// retrieveRecords returns the records of the channels of entries that exist, keyed by
// channel.
func retrieveRecords(
	ctx context.Context,
	channels *channel.Service,
	tx gorp.Tx,
	entries []readEntry,
) (map[channel.Key]channel.Channel, error) {
	keys := make([]channel.Key, 0, len(entries))
	for _, e := range entries {
		if e.channel != 0 {
			keys = append(keys, e.channel)
		}
	}
	records := make(map[channel.Key]channel.Channel, len(keys))
	if len(keys) == 0 {
		return records, nil
	}
	var chs []channel.Channel
	if err := channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	for _, ch := range chs {
		records[ch.Key()] = ch
	}
	return records, nil
}

// readIndexMigration sets the index flag of each stored v2 read channel from its
// channel record, since a client could leave the flag off an index channel or set it on
// a data channel. The flag is on only for the entry that timeEntry picks. An entry with
// no channel, or with a deleted one, keeps its flag. So does a disabled entry. The
// picked entry and an enabled flagged entry with a deleted channel lose their channel,
// so that the v3 migration makes one of them the time node. The time then goes to the
// index of the data channels, which is the channel of the picked entry.
func readIndexMigration(channels *channel.Service) gorp.Migration {
	return migrate.New(
		"v63_opcua_read_index_flag",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var cfgs []v2.ReadConfig
			if err := gorp.BindValues(
				gorp.NewRetrieve[uuid.UUID, *v2.ReadConfig](), &cfgs,
			).Exec(ctx, tx); err != nil {
				return err
			}
			w := gorp.WrapWriter[uuid.UUID, *v2.ReadConfig](tx)
			for i := range cfgs {
				c := &cfgs[i]
				entries := make([]readEntry, len(c.Channels))
				for j, ch := range c.Channels {
					entries[j] = readEntry{channel: ch.Channel, disabled: ch.Disabled}
				}
				records, err := retrieveRecords(ctx, channels, tx, entries)
				if err != nil {
					return err
				}
				timed := timeEntry(entries, records)
				for j := range c.Channels {
					ch := &c.Channels[j]
					if ch.Disabled || ch.Channel == 0 {
						continue
					}
					if _, ok := records[ch.Channel]; ok {
						ch.IsIndex = j == timed
					}
					if ch.IsIndex {
						ch.Channel = 0
					}
				}
				if err := w.Set(ctx, c); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// reconcileTime gives c the time node of an entry whose channel gives the time of
// every other entry, as readIndexMigration and the v3 migration do for stored configs.
// It covers imports and the configs that tasks held inline, which skip those steps, so
// an entry they flagged as an index reaches it as a channel. A config with a time node
// keeps it.
func reconcileTime(
	ctx context.Context,
	channels *channel.Service,
	tx gorp.Tx,
	c *ReadConfig,
) error {
	if c.Time != nil {
		return nil
	}
	entries := make([]readEntry, len(c.Channels))
	for i, ch := range c.Channels {
		entries[i] = readEntry{channel: ch.Channel, disabled: ch.Disabled}
	}
	records, err := retrieveRecords(ctx, channels, tx, entries)
	if err != nil {
		return err
	}
	i := timeEntry(entries, records)
	if i < 0 {
		return nil
	}
	ch := c.Channels[i]
	c.Time = &TimeNode{NodeID: ch.NodeID, NodeName: ch.NodeName, Field: ch.Field}
	c.Channels = append(c.Channels[:i:i], c.Channels[i+1:]...)
	return nil
}
