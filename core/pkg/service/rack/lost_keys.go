// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"math"

	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/x/kv"
)

// lostKeys is how many keys SkipLostKeys skips. A Core has 65,535 rack keys.
const lostKeys = 1 << 8

// SkipLostKeys raises the counter of rack keys of the Core with key host in db, the
// metadata store of a backup. The Core that made the backup could make racks after it,
// and a Driver that has the key of one takes the rack that has the key now. A Service
// opened on db then gives none of the next 256 keys, or half of what is left when that
// is less. Call it once on each copy of a backup, with no Service open on db.
func SkipLostKeys(ctx context.Context, db kv.ReadWriter, host node.Key) error {
	c, err := kv.NewCounter(ctx, db, counterKey(host))
	if err != nil {
		return err
	}
	_, err = c.Add(ctx, max(0, min(lostKeys, (math.MaxUint16-c.Value())/2)))
	return err
}

// counterKey returns the key of the record of the counter of host.
func counterKey(host node.Key) []byte { return []byte(host.String() + ".rack.counter") }
