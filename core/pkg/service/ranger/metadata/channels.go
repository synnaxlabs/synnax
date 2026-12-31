// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

const (
	setChannelName    = "sy_range_metadata_set"
	deleteChannelName = "sy_range_metadata_delete"
	// ActionChannelName names the channel that announces the action batches of pairs.
	ActionChannelName = "sy_range_metadata_action_set"
)

// ChannelMigration returns the migration that renames the channels that releases up
// to v0.62 announced metadata changes on, so they keep their keys. It must run before
// OpenService declares the channels.
func ChannelMigration(channels *channel.Service) gorp.Migration {
	return migrate.New(
		"v63_rename_range_metadata_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			w := channels.NewWriter(tx)
			for from, next := range map[string]string{
				"sy_range_kv_set":        setChannelName,
				"sy_range_kv_delete":     deleteChannelName,
				"sy_range_kv_action_set": ActionChannelName,
			} {
				if err := w.ChangeBuiltinHandle(ctx, from, next); err != nil {
					return err
				}
			}
			return nil
		},
	)
}
