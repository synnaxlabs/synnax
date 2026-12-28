// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the version 3 format of a stored channel. It stores the key of a
// channel whole. Its migrations stage how each channel took its time, then drop the
// index fields.
package v3

import (
	"context"
	"encoding/json"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v2 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v2"
	"github.com/synnaxlabs/x/set"
)

// IndexFactKVPrefix is the KV key prefix under which StageIndexFacts stages how each
// stored channel took its time. The rest of the key is the channel key. The migrations
// of a start read the staged entries, and the last of them deletes them.
const IndexFactKVPrefix = "sy_channel_index_fact/"

// StagedIndexFact is what StageIndexFacts stages for a channel.
type StagedIndexFact struct {
	// Index is the key of the index channel that timed the channel: its own key for an
	// index channel.
	Index Key `json:"index"`
	// IsIndex is true when the channel was an index channel.
	IsIndex bool `json:"is_index"`
}

// StageIndexFacts copies the index of each stored channel that is an index or has one
// into an entry under IndexFactKVPrefix, before Migration drops the fields. A channel
// whose index is gone had none.
var StageIndexFacts = migrate.New(
	"v63_stage_index_facts",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		var channels []v2.Channel
		if err := gorp.BindValues(
			gorp.NewRetrieve[v2.Key, *v2.Channel](), &channels,
		).Exec(ctx, tx); err != nil {
			return err
		}
		stored := make(set.Set[Key], len(channels))
		for _, c := range channels {
			stored.Add(c.Key())
		}
		for _, c := range channels {
			fact := StagedIndexFact{Index: c.Index(), IsIndex: c.IsIndex}
			if c.IsIndex {
				fact.Index = c.Key()
			}
			if fact.Index == 0 || !stored.Contains(fact.Index) {
				continue
			}
			blob, err := json.Marshal(fact)
			if err != nil {
				return err
			}
			key := []byte(IndexFactKVPrefix + c.Key().String())
			if err = tx.Set(ctx, key, blob); err != nil {
				return err
			}
		}
		return nil
	},
)

// Migration stores the key of each channel whole, and drops its leaseholder and local
// key, its concurrency, which follows from Virtual, and its index fields, which
// StageIndexFacts staged.
var Migration = migrate.NewEntry(
	"v63_store_whole_key",
	func(ctx context.Context, old v2.Channel) (Channel, error) {
		c, err := autoMigrateChannel(ctx, old)
		if err != nil {
			return Channel{}, err
		}
		c.RawKey = old.Key()
		return c, nil
	},
)
