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

	"github.com/synnaxlabs/gorp"
)

// ImportFactsOf returns how each channel among keys took its time on the v0.62 Core
// that a file comes from, by key. Before the upgrade it returns IndexFactsOf. After it,
// the fact comes from the RetiredClock that names the channel, so an index channel that
// the upgrade removed has one too, although it has no record.
func ImportFactsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	keys Keys,
) (map[Key]IndexFact, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	facts, err := IndexFactsOf(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	clocks, err := RetiredClocks(ctx, snap)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if clock, ok := clocks[key]; ok {
			fact, stays := facts[key]
			if !stays {
				fact = IndexFact{Key: key, Handle: clock.Path}
			}
			fact.Index, fact.IsIndex = key, true
			facts[key] = fact
		}
	}
	for _, clock := range clocks {
		for _, user := range clock.Users {
			if fact, ok := facts[user]; ok {
				fact.Index = clock.Key
				facts[user] = fact
			}
		}
	}
	return facts, nil
}
