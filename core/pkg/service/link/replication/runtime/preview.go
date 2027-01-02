// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/x/telem"
)

// Preview returns what a save of rule would change, and what this Core stores of the
// channels that rule would copy. It asks the other Core nothing and changes nothing. It
// returns the errors of replication.Service.Draft.
func (r *Runtime) Preview(
	ctx context.Context,
	rule replication.Rule,
) (replication.Preview, error) {
	var (
		p    replication.Preview
		keys channel.Keys
	)
	if err := r.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p, keys, err = r.cfg.Replication.Draft(ctx, snap, rule)
		return err
	}); err != nil || len(keys) == 0 {
		return p, err
	}
	usage, err := r.cfg.Framer.DiskUsage(ctx, keys)
	if err != nil {
		return replication.Preview{}, err
	}
	now := telem.Now()
	recent, err := r.cfg.Framer.DiskUsage(
		ctx, keys, now.Add(-telem.Hour).Range(now),
	)
	if err != nil {
		return replication.Preview{}, err
	}
	for _, key := range keys {
		stored := usage.Channels[cesium.ChannelKey(key)]
		p.Size += stored.Size
		p.LastHour += recent.Channels[cesium.ChannelKey(key)].Size
		if stored.Stored.IsZero() {
			continue
		}
		if p.Oldest == nil || stored.Stored.Start < *p.Oldest {
			p.Oldest = &stored.Stored.Start
		}
	}
	return p, nil
}
