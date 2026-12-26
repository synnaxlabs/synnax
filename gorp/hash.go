// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/x/content"
)

// HashEntry writes to h the JSON of the entry of t with the given key, read through
// snap, after strip clears each field that must not change the hash. When key is nil or
// no entry has it, HashEntry writes only that the entry is absent. It returns the
// stripped entry, or the zero E when the entry is absent.
func (t *Table[K, E]) HashEntry(
	ctx context.Context,
	snap Snapshot,
	h *content.Hash,
	key *K,
	strip func(e E),
) (E, error) {
	var (
		zero  E
		found []E
	)
	if key != nil {
		if err := t.NewRetrieve().
			Where(MatchKeys[K, E](*key)).
			SkipMissingKeys().
			Entries(&found).
			Exec(ctx, snap); err != nil {
			return zero, err
		}
	}
	h.Bool(len(found) != 0)
	if len(found) == 0 {
		return zero, nil
	}
	strip(found[0])
	b, err := json.Marshal(found[0], json.Deterministic(true))
	if err != nil {
		return zero, err
	}
	h.Bytes(b)
	return found[0], nil
}
