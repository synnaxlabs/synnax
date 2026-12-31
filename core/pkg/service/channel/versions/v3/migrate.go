// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"context"
	"encoding/json"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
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

// Migration stores the key of each channel whole, moves its name, which the passes of
// version 1 made a handle, to its handle, and drops its leaseholder and local key, its
// concurrency, which follows from Virtual, and its index fields, which StageIndexFacts
// staged.
var Migration = migrate.NewEntry(
	"v63_store_whole_key",
	func(ctx context.Context, old v2.Channel) (Channel, error) {
		c, err := autoMigrateChannel(ctx, old)
		if err != nil {
			return Channel{}, err
		}
		c.RawKey = old.Key()
		c.Handle, c.Name = old.Name, ""
		return c, nil
	},
)

// maxNameLength is the most characters that the schema accepts in a name.
const maxNameLength = 1024

// NameMigration gives each channel whose old name was not a handle that name, with each
// invalid byte as U+FFFD, and cut to the longest name that a channel can hold. It reads
// the renames that version 1 staged (v1.StagedRenames).
var NameMigration = migrate.New(
	"v63_channel_names",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		renames, err := v1.StagedRenames(tx)
		if err != nil {
			return err
		}
		names := make(map[string]string, len(renames))
		for _, r := range renames {
			if r.Reason == v1.ReasonFormat {
				names[r.ID.Key] = nameFrom(r.From)
			}
		}
		if len(names) == 0 {
			return nil
		}
		var channels []Channel
		if err = gorp.BindValues(gorp.NewRetrieve[Key, *Channel]().
			Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
				_, ok := names[c.Key().String()]
				return ok, nil
			})), &channels).
			Exec(ctx, tx); err != nil {
			return err
		}
		for i := range channels {
			channels[i].Name = names[channels[i].Key().String()]
		}
		return gorp.WrapWriter[Key, *Channel](tx).
			Set(ctx, lo.ToSlicePtr(channels)...)
	},
)

// nameFrom returns the name that a channel keeps of old.
func nameFrom(old string) string {
	name := []rune(old)
	return string(name[:min(len(name), maxNameLength)])
}
