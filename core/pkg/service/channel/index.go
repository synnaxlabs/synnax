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
	"bytes"
	"context"
	"encoding/json"
	"strconv"

	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// IndexFact is how a channel of a v0.62 Core took its time: as an index channel, by its
// index channel, or by neither. The migration chain of the channel table stages the
// facts, and Writer.DeleteIndexFacts deletes them at the end of the upgrade. From then
// on no channel was an index channel or had one.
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
	staged, err := stagedIndexFacts(snap)
	if err != nil {
		return nil, err
	}
	return indexFacts(ctx, snap, gorp.NewRetrieve[Key, *Channel](), staged)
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
	staged := make(map[Key]v3.StagedIndexFact, len(keys))
	for _, key := range keys {
		fact, err := stagedIndexFact(snap, key)
		if err != nil {
			return nil, err
		}
		staged[key] = fact
	}
	return indexFacts(ctx, snap, gorp.NewRetrieve[Key, *Channel]().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), staged)
}

// indexFacts returns the fact of each channel that q finds, given the staged facts.
func indexFacts(
	ctx context.Context,
	snap gorp.Snapshot,
	q gorp.Retrieve[Key, *Channel],
	staged map[Key]v3.StagedIndexFact,
) (map[Key]IndexFact, error) {
	var channels []Channel
	if err := gorp.BindValues(q, &channels).Exec(ctx, snap); err != nil {
		return nil, err
	}
	facts := make(map[Key]IndexFact, len(channels))
	for _, c := range channels {
		s := staged[c.Key()]
		facts[c.Key()] = IndexFact{
			Key:     c.Key(),
			Name:    c.Name,
			Index:   s.Index,
			IsIndex: s.IsIndex,
			Virtual: c.Virtual,
		}
	}
	return facts, nil
}

// TimingIndexes returns the index channels that timed another channel, given the facts
// that snap holds. The time of a message that writes one of them belongs to its other
// channels, so no read holds one.
func TimingIndexes(snap gorp.Snapshot) (set.Set[Key], error) {
	staged, err := stagedIndexFacts(snap)
	if err != nil {
		return nil, err
	}
	indexes := make(set.Set[Key])
	for _, f := range staged {
		if !f.IsIndex && f.Index != 0 {
			indexes.Add(f.Index)
		}
	}
	return indexes, nil
}

// ClearIndexFacts makes each channel of keys one that was no index channel and had
// none.
func ClearIndexFacts(ctx context.Context, tx gorp.Tx, keys Keys) error {
	for _, key := range keys {
		if err := tx.Delete(ctx, indexFactKey(key)); err != nil {
			return err
		}
	}
	return nil
}

// DeleteIndexFacts deletes the facts of every channel, which ends the upgrade from
// index channels.
func (w Writer) DeleteIndexFacts(ctx context.Context) error {
	staged, err := stagedIndexFacts(w.tx)
	if err != nil {
		return err
	}
	for key := range staged {
		if err = w.tx.Delete(ctx, indexFactKey(key)); err != nil {
			return err
		}
	}
	return nil
}

func indexFactKey(key Key) []byte { return []byte(v3.IndexFactKVPrefix + key.String()) }

// stagedIndexFact returns the staged fact of key, or an empty one when none is staged.
func stagedIndexFact(
	snap gorp.Snapshot,
	key Key,
) (v3.StagedIndexFact, error) {
	b, closer, err := snap.Get(indexFactKey(key))
	if errors.Is(err, query.ErrNotFound) {
		return v3.StagedIndexFact{}, nil
	}
	if err != nil {
		return v3.StagedIndexFact{}, err
	}
	var fact v3.StagedIndexFact
	err = json.Unmarshal(b, &fact)
	if err = errors.Combine(err, closer.Close()); err != nil {
		return v3.StagedIndexFact{}, err
	}
	return fact, nil
}

// stagedIndexFacts returns the facts that the migration chain staged and no migration
// deleted, by channel key.
func stagedIndexFacts(
	snap gorp.Snapshot,
) (staged map[Key]v3.StagedIndexFact, err error) {
	iter, err := snap.OpenIterator(kv.IterPrefix([]byte(v3.IndexFactKVPrefix)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	staged = make(map[Key]v3.StagedIndexFact)
	for iter.First(); iter.Valid(); iter.Next() {
		suffix := bytes.TrimPrefix(iter.Key(), []byte(v3.IndexFactKVPrefix))
		key, err := strconv.ParseUint(string(suffix), 10, 32)
		if err != nil {
			return nil, err
		}
		var fact v3.StagedIndexFact
		if err = json.Unmarshal(iter.Value(), &fact); err != nil {
			return nil, err
		}
		staged[Key(key)] = fact
	}
	return staged, iter.Error()
}
