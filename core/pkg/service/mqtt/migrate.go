// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// ICDMigration returns the migration that moves the staged plain targets of each write
// config into an ICD named after its task. A channel field with enum values gets an
// enumeration. A target with no channel takes the one that its device in legacy stores
// for its topic, since the lift reads the type of its field from the channel.
func (s *Service) ICDMigration(
	names config.TaskNames,
	legacy *device.Service,
) gorp.Migration {
	const key = "v63_mqtt_write_resolve"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			rows, err := legacy.RetrieveMake(ctx, tx, legacyMake)
			if err != nil {
				return err
			}
			f, err := s.newChannelFiller(ctx, tx, ins, rows)
			if err != nil {
				return err
			}
			intern := s.writes.enumerations.NewWriter(tx).NewInterner().Intern
			return config.StagedMigration(
				key,
				v3.StagedTargetsKVPrefix,
				names,
				func(
					ctx context.Context,
					tx gorp.Tx,
					ins alamos.Instrumentation,
					task string,
					cfg *WriteConfig,
					staged v3.InlineWrite,
				) error {
					f.fillTargets(cfg.Device, staged.Targets)
					cfg.Inline = &staged
					ic, _, err := v3.ResolveWriteConfig(
						ctx,
						tx,
						s.writes.channels,
						task,
						cfg,
						intern,
						v3.NoteLift(ins, cfg.Key),
					)
					if err != nil {
						return err
					}
					return s.writes.icds.NewWriter(tx).
						WithRenameIfTaken(true).
						Create(ctx, &ic)
				},
			).Run(ctx, tx, ins)
		},
	)
}
