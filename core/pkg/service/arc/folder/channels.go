// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package folder

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

const (
	// SetChannelName is the channel that carries each created or changed folder.
	SetChannelName = "sy_arc_folder_set"
	// DeleteChannelName is the channel that carries the key of each deleted folder.
	DeleteChannelName = "sy_arc_folder_delete"
	// ActionChannelName is the channel that carries the action batches of folders.
	ActionChannelName = "sy_arc_folder_action_set"
)

// ChannelMigration returns the migration that renames the channels that releases up
// to v0.62 announced folder changes on, so they keep their keys. It must run before
// the Arc service declares the channels.
func ChannelMigration(channels *channel.Service) gorp.Migration {
	return migrate.New(
		"v63_rename_arc_directory_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			w := channels.NewWriter(tx)
			for from, next := range map[string]string{
				"sy_arc_directory_set":        SetChannelName,
				"sy_arc_directory_delete":     DeleteChannelName,
				"sy_arc_directory_action_set": ActionChannelName,
			} {
				if err := w.ChangeBuiltinHandle(ctx, from, next); err != nil {
					return err
				}
			}
			return nil
		},
	)
}
