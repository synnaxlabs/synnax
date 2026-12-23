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
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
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
func timeEntry(entries []readEntry, facts map[channel.Key]channel.IndexFact) int {
	for i, e := range entries {
		idx, ok := facts[e.channel]
		if e.disabled || !ok || !idx.IsIndex {
			continue
		}
		timed := 0
		for j, o := range entries {
			ch, ok := facts[o.channel]
			if j == i || o.disabled || !ok || ch.Virtual {
				continue
			}
			if ch.IsIndex || ch.Index != idx.Key {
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

// entryFacts returns the index fact of each channel of entries that exists, by key.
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
	return channel.IndexFactsOf(ctx, tx, keys)
}

// readIndexMigration sets the index flag of each stored v2 read channel from its
// channel record, since a client could leave the flag off an index channel or set it on
// a data channel. The flag is on only for the entry that timeEntry picks. An entry with
// no channel, or with a deleted one, keeps its flag. So does a disabled entry.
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
				timed := timeEntry(entries, facts)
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

// reconcileTime gives c the time node of an entry whose channel gives the time of
// every other entry, as readIndexMigration and the v3 migration do for stored configs.
// It covers imports and the configs that tasks held inline, which skip those steps. A
// config with a time node keeps it.
func reconcileTime(
	ctx context.Context,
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
	facts, err := entryFacts(ctx, tx, entries)
	if err != nil {
		return err
	}
	i := timeEntry(entries, facts)
	if i < 0 {
		return nil
	}
	c.Time = timeNodeOf(c.Channels[i])
	c.Channels = append(c.Channels[:i:i], c.Channels[i+1:]...)
	return nil
}

// readParts returns the entries of c split by their times, as config.SplitTimes does. A
// config with a time node has one part.
func readParts(
	ctx context.Context,
	tx gorp.Tx,
	c *ReadConfig,
) ([]config.TimePart, error) {
	if c.Time != nil {
		return make([]config.TimePart, 1), nil
	}
	entries := make([]readEntry, len(c.Channels))
	for i, ch := range c.Channels {
		entries[i] = readEntry{channel: ch.Channel, disabled: ch.Disabled}
	}
	facts, err := entryFacts(ctx, tx, entries)
	if err != nil {
		return nil, err
	}
	timed := make([]config.TimedEntry, len(entries))
	for i, e := range entries {
		timed[i] = config.TimedEntry{Fact: facts[e.channel], Disabled: e.disabled}
	}
	return config.SplitTimes(timed, -1), nil
}

// timeNodeOf returns the time node of the entry ch.
func timeNodeOf(ch ReadChannel) *TimeNode {
	return &TimeNode{NodeID: ch.NodeID, NodeName: ch.NodeName, Field: ch.Field}
}

// TimeMigration returns the migration that gives each stored read config one time. A
// config whose entries have more than one time keeps the entries of the first, and each
// other time goes to a new task that split creates. The Driver stamped the data of each
// index with no time node, so those entries share one time.
func (s *Service) TimeMigration(split config.SplitTask) gorp.Migration {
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
				c := &cfgs[i]
				parts, err := readParts(ctx, tx, c)
				if err != nil {
					return err
				}
				if len(parts) == 1 {
					continue
				}
				further := make([]ReadConfig, len(parts))
				for j, p := range parts {
					further[j] = *c
					further[j].Channels = make([]ReadChannel, len(p.Entries))
					for k, at := range p.Entries {
						further[j].Channels[k] = c.Channels[at]
					}
					if p.Time >= 0 {
						further[j].Time = timeNodeOf(c.Channels[p.Time])
					}
				}
				if err = w.Set(ctx, &further[0]); err != nil {
					return err
				}
				if err = split.Store(ctx, tx, c.Key, further[1:]); err != nil {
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
	parts, err := readParts(ctx, tx, c)
	if err != nil || len(parts) == 1 {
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
