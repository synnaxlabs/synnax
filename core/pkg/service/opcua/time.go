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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
)

// readEntry is the part of a read channel that timeParts reads.
type readEntry struct {
	channel  channel.Key
	disabled bool
}

// timeParts returns the parts that config.SplitTimes makes of entries, or nil when no
// entry gives a time.
func timeParts(
	entries []readEntry,
	facts map[channel.Key]channel.IndexFact,
) []config.TimePart {
	timed := make([]config.TimedEntry, len(entries))
	for i, e := range entries {
		timed[i] = config.TimedEntry{Fact: facts[e.channel], Disabled: e.disabled}
	}
	parts := config.SplitTimes(timed, -1)
	if parts[0].Time < 0 {
		return nil
	}
	return parts
}

// entryFacts returns the v0.62 index fact of each channel of entries that exists, or
// that was an index channel until the upgrade, by key.
func entryFacts(
	ctx context.Context,
	tx gorp.Tx,
	entries []readEntry,
) (map[channel.Key]channel.IndexFact, error) {
	keys := make(channel.Keys, 0, len(entries))
	for _, e := range entries {
		if e.channel != 0 {
			keys = append(keys, e.channel)
		}
	}
	return channel.ImportFactsOf(ctx, tx, keys)
}

// readIndexMigration sets the index flag of each stored v2 read channel from its
// channel record, since a client could leave the flag off an index channel or set it on
// a data channel. The flag is on only for an entry that gives the one time of the read.
// An entry with no channel, or with a deleted one, keeps its flag. So does a disabled
// entry.
func readIndexMigration() gorp.Migration {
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
				facts, err := entryFacts(ctx, tx, entries)
				if err != nil {
					return err
				}
				timed := -1
				if parts := timeParts(entries, facts); len(parts) == 1 {
					timed = parts[0].Time
				}
				for j := range c.Channels {
					ch := &c.Channels[j]
					if _, ok := facts[ch.Channel]; ok && !ch.Disabled {
						ch.IsIndex = j == timed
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

// restoreTimeEntry puts the entry that the v3 migration made the time node of c back
// among its channels, when tx holds the channel of the entry. The channel records then
// decide the times of c, as readIndexMigration does for stored configs. old is c before
// that migration.
func restoreTimeEntry(
	ctx context.Context,
	tx gorp.Tx,
	old msgpack.EncodedJSON,
	c *ReadConfig,
) error {
	var before struct {
		Channels []v2.ReadChannel `json:"channels"`
	}
	if err := old.Unmarshal(&before); err != nil {
		return err
	}
	if c.Time == nil {
		return restoreTimeChannels(ctx, tx, before.Channels, c)
	}
	at := slices.IndexFunc(before.Channels, func(ch v2.ReadChannel) bool {
		return ch.IsIndex && !ch.Disabled
	})
	if at < 0 {
		return nil
	}
	entry, err := v3.MigrateReadChannel(ctx, before.Channels[at])
	if err != nil {
		return err
	}
	facts, err := entryFacts(ctx, tx, []readEntry{{channel: entry.Channel}})
	if err != nil {
		return err
	}
	if _, ok := facts[entry.Channel]; !ok {
		return nil
	}
	c.Time = nil
	c.Channels = slices.Insert(c.Channels, at, entry)
	return restoreTimeChannels(ctx, tx, before.Channels, c)
}

// restoreTimeChannels gives each entry of c the channel that its entry in before has,
// when that channel was an index channel until the upgrade. The decode of c cleared it,
// since it has no record. The entries of c are those of before, in order.
func restoreTimeChannels(
	ctx context.Context,
	tx gorp.Tx,
	before []v2.ReadChannel,
	c *ReadConfig,
) error {
	entries := make([]readEntry, len(before))
	for i, ch := range before {
		entries[i] = readEntry{channel: ch.Channel}
	}
	facts, err := entryFacts(ctx, tx, entries)
	if err != nil {
		return err
	}
	for i, ch := range before {
		if facts[ch.Channel].IsIndex {
			c.Channels[i].Channel = ch.Channel
		}
	}
	return nil
}

// reconcileTime gives c the time node of the entry that gives the one time of its read,
// as readIndexMigration and the v3 migration do for stored configs. It covers imports
// of v0.62 files and the configs that tasks held inline, which skip those steps. A
// config with a time node keeps it, and one with more than one time does not change.
func reconcileTime(
	ctx context.Context,
	tx gorp.Tx,
	c *ReadConfig,
) error {
	parts, err := readParts(ctx, tx, *c)
	if err != nil || len(parts) != 1 {
		return err
	}
	*c = withPart(*c, parts[0])
	return nil
}

// readParts returns the entries of c split by their times, as timeParts does. It
// returns nil when c has a time node.
func readParts(
	ctx context.Context,
	tx gorp.Tx,
	c ReadConfig,
) ([]config.TimePart, error) {
	if c.Time != nil {
		return nil, nil
	}
	entries := make([]readEntry, len(c.Channels))
	for i, ch := range c.Channels {
		entries[i] = readEntry{channel: ch.Channel, disabled: ch.Disabled}
	}
	facts, err := entryFacts(ctx, tx, entries)
	if err != nil {
		return nil, err
	}
	return timeParts(entries, facts), nil
}

// withPart returns c with only the time and the entries of p.
func withPart(c ReadConfig, p config.TimePart) ReadConfig {
	entries := c.Channels
	if p.Time >= 0 {
		c.Time = timeNodeOf(entries[p.Time])
	}
	c.Channels = make([]ReadChannel, len(p.Entries))
	for i, at := range p.Entries {
		c.Channels[i] = entries[at]
	}
	return c
}

// timeNodeOf returns the time node of the entry ch.
func timeNodeOf(ch ReadChannel) *TimeNode {
	return &TimeNode{NodeID: ch.NodeID, NodeName: ch.NodeName, Field: ch.Field}
}

// TimeMigration returns the migration that gives each stored read config one time. A
// config whose entries have more than one time keeps the entries of the first, and each
// other time goes to a new task that create makes. The Driver stamped the data of each
// index with no time node, so those entries share one time.
func (s *Service) TimeMigration(create config.SplitTask) gorp.Migration {
	return migrate.New(
		"v63_opcua_read_times",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var cfgs []ReadConfig
			if err := gorp.BindValues(
				gorp.NewRetrieve[uuid.UUID, *ReadConfig](), &cfgs,
			).Exec(ctx, tx); err != nil {
				return err
			}
			w := gorp.WrapWriter[uuid.UUID, *ReadConfig](tx)
			for i := range cfgs {
				parts, err := readParts(ctx, tx, cfgs[i])
				if err != nil {
					return err
				}
				if len(parts) == 0 {
					continue
				}
				split := make([]ReadConfig, len(parts))
				for j, p := range parts {
					split[j] = withPart(cfgs[i], p)
				}
				if err = w.Set(ctx, &split[0]); err != nil {
					return err
				}
				if err = create.Store(ctx, tx, cfgs[i].Key, split[1:]); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// importTimes gives the config c of an imported task its first time. It disables the
// entries with another time, and writes a warning status that names them.
func importTimes(
	ctx context.Context,
	statuses *status.Service,
	tx gorp.Tx,
	name string,
	c *ReadConfig,
) error {
	parts, err := readParts(ctx, tx, *c)
	if err != nil || len(parts) < 2 {
		return err
	}
	var disabled []string
	disable := func(i int) {
		ch := &c.Channels[i]
		if ch.Disabled {
			return
		}
		ch.Disabled = true
		label := ch.Name
		if label == "" {
			label = ch.NodeID
		}
		disabled = append(disabled, strconv.Quote(label))
	}
	for _, p := range parts[1:] {
		if p.Time >= 0 {
			disable(p.Time)
		}
		for _, i := range p.Entries {
			disable(i)
		}
	}
	at := parts[0].Time
	c.Time = timeNodeOf(c.Channels[at])
	c.Channels = append(c.Channels[:at:at], c.Channels[at+1:]...)
	return statuses.NewWriter(tx).Set(ctx, &status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Imported a task with some channels disabled",
		Description: fmt.Sprintf(
			"A read now stores all its values at one time. The file gives more than "+
				"one time to a read, so these channels are disabled: %s. To read "+
				"them, create a second task that has their time.",
			strings.Join(disabled, ", "),
		),
		Time: telem.Now(),
	})
}
