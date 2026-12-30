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

	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/kv"
)

const (
	// lostKeys is how many keys SkipLostKeys skips of those that channels and clocks
	// share, of which a Core has about four billion.
	lostKeys = 1 << 20
	// lostFreeKeys is how many keys of free channels SkipLostKeys skips. A Core has
	// about one million.
	lostFreeKeys = 1 << 14
)

// SkipLostKeys raises the counters of the Core with key host in db, the metadata store
// of a backup. The Core that made the backup could give keys after it, and those keys
// can live on in a copy on another Core or in a Driver that never stopped. A Service
// opened on db then gives none of the next 1,048,576 keys of channels and clocks, and
// none of the next 16,384 keys of free channels, or half of what is left when that is
// less. Call it once on each copy of a backup, with no Service open on db.
func SkipLostKeys(ctx context.Context, db kv.ReadWriter, host node.Key) error {
	keys, err := newKeyCounter(ctx, db, host)
	if err != nil {
		return err
	}
	free, err := newLocalCounter(ctx, db, freeCounterKey(host))
	if err != nil {
		return err
	}
	if err = keys.skip(ctx, lostKeys); err != nil {
		return err
	}
	return free.skip(ctx, lostFreeKeys)
}

// freeCounterKey returns the key of the record of the counter of host for the keys of
// free channels.
func freeCounterKey(host node.Key) []byte {
	return []byte(host.String() + ".distribution.channel.counter.free")
}
