// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
)

// TimedEntry is an entry of a v0.62 read, as SplitTimes reads it.
type TimedEntry struct {
	// Fact is the index fact of the channel that the entry writes. It is zero when the
	// entry has no channel or a deleted one.
	Fact channel.IndexFact
	// Disabled is true when the read skips the entry.
	Disabled bool
}

// TimePart is the entries of a read that share one time.
type TimePart struct {
	// Time is the position of the entry that gives the time, or -1 when none does and
	// the Driver stamps the part.
	Time int
	// Entries are the positions of the entries of the part, in order, without Time.
	Entries []int
}

// SplitTimes splits the entries of one v0.62 read into parts that each have one time.
// It returns at least one part. An enabled entry on an index channel gives the time of
// the enabled entries on the data channels of that index. The Driver stamped the
// entries on data channels of any other index, so those make one part, the last. The
// entry at position first leads when it gives a time, and the other parts follow the
// order of the entries that give their times. The first part also takes each entry with
// no part of its own: one on a channel with no index, one with no channel, one on an
// index channel that gives no other entry its time, and a disabled one whose index
// times no enabled entry.
func SplitTimes(entries []TimedEntry, first int) []TimePart {
	// at holds the position of the entry that writes each index channel.
	at := make(map[channel.Key]int)
	for i, e := range entries {
		if _, ok := at[e.Fact.Key]; !ok && e.Fact.IsIndex && !e.Disabled {
			at[e.Fact.Key] = i
		}
	}
	// timeOf returns the position of the entry that times entry i, or -1 for the
	// Driver. It returns false when i has no time of its own.
	timeOf := func(i int) (int, bool) {
		f := entries[i].Fact
		if f.IsIndex || f.Index == 0 {
			return 0, false
		}
		if t, ok := at[f.Index]; ok {
			return t, true
		}
		return -1, true
	}
	used := make(set.Set[int])
	for i, e := range entries {
		if t, ok := timeOf(i); ok && !e.Disabled {
			used.Add(t)
		}
	}
	var times []int
	for i := range entries {
		if used.Contains(i) {
			times = append(times, i)
		}
	}
	if i := slices.Index(times, first); i > 0 {
		times = slices.Insert(slices.Delete(times, i, i+1), 0, first)
	}
	if used.Contains(-1) || len(times) == 0 {
		times = append(times, -1)
	}
	parts := make([]TimePart, len(times))
	for i, t := range times {
		parts[i].Time = t
	}
	for i := range entries {
		if used.Contains(i) {
			continue
		}
		p := 0
		if t, ok := timeOf(i); ok {
			p = max(slices.Index(times, t), 0)
		}
		parts[p].Entries = append(parts[p].Entries, i)
	}
	return parts
}

// SplitTask creates a task for each of configs beside the task that owns the config
// with key from, with the name, the type, and the rack of that task. It reports the new
// tasks
// to the user, and returns their keys, which are the keys of their configs.
type SplitTask func(
	ctx context.Context,
	tx gorp.Tx,
	from uuid.UUID,
	configs ...msgpack.EncodedJSON,
) ([]uuid.UUID, error)

// Store creates a task for each of parts, which hold what a migration took out of the
// config with key from, and gives each part the key of its task. It checks no part, as
// a
// part can hold a break that the old config had or name a record that a later migration
// moves. It does nothing when there are no parts.
func (split SplitTask) Store[E any, PE interface {
	*E
	gorp.Entry[uuid.UUID]
	SetKey(uuid.UUID)
}](ctx context.Context, tx gorp.Tx, from uuid.UUID, parts []E) error {
	if len(parts) == 0 {
		return nil
	}
	drafts := make([]msgpack.EncodedJSON, len(parts))
	for i := range drafts {
		drafts[i] = msgpack.EncodedJSON{}
	}
	keys, err := split(ctx, tx, from, drafts...)
	if err != nil {
		return err
	}
	entries := make([]PE, len(parts))
	for i := range parts {
		entries[i] = PE(&parts[i])
		entries[i].SetKey(keys[i])
	}
	return gorp.WrapWriter[uuid.UUID, PE](tx).Set(ctx, entries...)
}
