// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// ICDMigration returns the migration that moves the staged fields of each read config
// into an ICD named after its task. A field with enum values gets an enumeration. An
// endpoint whose fields have more than one time keeps the fields of one, and each other
// time goes to a new task that split creates. A field with no channel takes the one
// that
// its device in legacy stores for its pointer, since the lift reads the type of a field
// from its channel.
func (s *Service) ICDMigration(
	names config.TaskNames,
	split config.SplitTask,
	legacy *device.Service,
) gorp.Migration {
	const key = "v63_http_read_icd"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			f, err := s.newChannelFiller(ctx, tx, ins, legacy)
			if err != nil {
				return err
			}
			if err = config.EachStaged(ctx, tx, v5.StagedFieldsKVPrefix,
				func(cfg *ReadConfig, staged v5.InlineRead) {
					for _, ep := range staged.Endpoints {
						f.own.add(cfg.Device, ep.Path, pointersOf(ep)...)
					}
				},
			); err != nil {
				return err
			}
			intern := s.cfg.Enumeration.NewWriter(tx).NewInterner().Intern
			return config.StagedMigration(
				key,
				v5.StagedFieldsKVPrefix,
				names,
				func(
					ctx context.Context,
					tx gorp.Tx,
					ins alamos.Instrumentation,
					task string,
					cfg *ReadConfig,
					staged v5.InlineRead,
				) error {
					f.fillReads(cfg.Device, staged.Endpoints)
					cfg.Inline = &staged
					resolved, _, err := v5.ResolveReadConfig(
						ctx,
						tx,
						s.resolver.channels,
						task,
						cfg,
						intern,
						v5.NoteLift(ins, cfg.Key),
					)
					if err != nil {
						return err
					}
					if err = s.resolver.icds.NewWriter(tx).
						WithRenameIfTaken(true).
						Create(ctx, &resolved.ICD); err != nil {
						return err
					}
					return split.Store(ctx, tx, cfg.Key, resolved.Further)
				},
			).Run(ctx, tx, ins)
		},
	)
}

// WriteICDMigration returns the migration that moves the staged channel and fields of
// each write config into an ICD named after its task. A channel field with enum values
// gets an enumeration. An endpoint with no channel takes the one that its device in
// legacy stores for its path.
func (s *Service) WriteICDMigration(
	names config.TaskNames,
	legacy *device.Service,
) gorp.Migration {
	const key = "v63_http_write_icd"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			f, err := s.newChannelFiller(ctx, tx, ins, legacy)
			if err != nil {
				return err
			}
			if err = config.EachStaged(ctx, tx, v5.StagedWriteFieldsKVPrefix,
				func(cfg *WriteConfig, staged v5.InlineWrite) {
					for _, ep := range staged.Endpoints {
						f.own.add(cfg.Device, ep.Path)
					}
				},
			); err != nil {
				return err
			}
			intern := s.cfg.Enumeration.NewWriter(tx).NewInterner().Intern
			return config.StagedMigration(
				key,
				v5.StagedWriteFieldsKVPrefix,
				names,
				func(
					ctx context.Context,
					tx gorp.Tx,
					ins alamos.Instrumentation,
					task string,
					cfg *WriteConfig,
					staged v5.InlineWrite,
				) error {
					f.fillWrites(cfg, staged.Endpoints)
					cfg.Inline = &staged
					ic, _, err := v5.ResolveWriteConfig(
						ctx,
						tx,
						s.writes.channels,
						task,
						cfg,
						intern,
						v5.NoteWriteLift(ins, cfg.Key),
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
