// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
)

// IndexFact is how a channel of a v0.62 Core took its time: as an index channel, by its
// index channel, or by neither.
type IndexFact struct {
	// Key is the key of the channel.
	Key Key
	// Name is the name of the channel, or the path of one that has no record.
	Name string
	// Index is the key of the index channel that timed the channel: its own key for an
	// index channel, or 0 for none.
	Index Key
	// IsIndex is true when the channel was an index channel.
	IsIndex bool
	// Virtual is true when the Core does not store the channel.
	Virtual bool
}

// IndexFacts returns the fact of each channel that snap holds, by key.
func IndexFacts(ctx context.Context, snap gorp.Snapshot) (map[Key]IndexFact, error) {
	return indexFacts(ctx, snap, gorp.NewRetrieve[Key, *Channel]())
}

// IndexFactsOf returns the fact of each channel among keys that snap holds, by key.
func IndexFactsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
) (map[Key]IndexFact, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	return indexFacts(ctx, snap, gorp.NewRetrieve[Key, *Channel]().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys())
}

func indexFacts(
	ctx context.Context,
	snap gorp.Snapshot,
	q gorp.Retrieve[Key, *Channel],
) (map[Key]IndexFact, error) {
	var channels []Channel
	if err := gorp.BindValues(q, &channels).Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.SliceToMap(channels, func(c Channel) (Key, IndexFact) {
		f := IndexFact{
			Key:     c.Key(),
			Name:    c.Name,
			Index:   c.Index(),
			IsIndex: c.IsIndex,
			Virtual: c.Virtual,
		}
		if f.IsIndex {
			f.Index = f.Key
		}
		return f.Key, f
	}), nil
}

// ClearIndexFacts makes each channel of keys that tx holds one that was no index
// channel and had none.
func ClearIndexFacts(ctx context.Context, tx gorp.Tx, keys Keys) error {
	if len(keys) == 0 {
		return nil
	}
	var channels []Channel
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel]().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &channels).
		Exec(ctx, tx); err != nil {
		return err
	}
	if len(channels) == 0 {
		return nil
	}
	entries := make([]*Channel, len(channels))
	for i := range channels {
		channels[i].IsIndex, channels[i].LocalIndex = false, 0
		entries[i] = &channels[i]
	}
	return gorp.WrapWriter[Key, *Channel](tx).Set(ctx, entries...)
}

// indexReference returns the reference from a data channel to its index channel. A
// delete of an index that a data channel uses fails.
func indexReference() *gorp.KeyReference[Key, *Channel, Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Channel, Key]{
		Name:     "index",
		Table:    tableName,
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Tag:      DirectionRead.Tag(),
		Targets: func(c *Channel) []Key {
			if c.IsIndex || c.LocalIndex == 0 {
				return nil
			}
			return []Key{c.Index()}
		},
		Detach: func(c *Channel, _ Key) { c.LocalIndex = 0 },
	})
}
