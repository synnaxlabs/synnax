// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// ICDMigration returns the migration that moves the staged records of each read config
// into an ICD named after its task. A field with enum values gets an enumeration.
func (s *Service) ICDMigration(names config.TaskNames) gorp.Migration {
	const key = "v63_kafka_read_icd"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			intern := s.resolver.enumerations.NewWriter(tx).NewInterner().Intern
			return config.StagedMigration(
				key,
				v1.StagedRecordsKVPrefix,
				names,
				func(
					ctx context.Context,
					tx gorp.Tx,
					ins alamos.Instrumentation,
					task string,
					cfg *ReadConfig,
					staged v1.InlineRead,
				) error {
					cfg.Inline = &staged
					note := v1.NoteLift(ins, cfg.Key)
					old, _, err := v1.ResolveReadConfig(
						ctx, tx, s.resolver.channels, task, cfg, note,
					)
					if err != nil {
						return err
					}
					ic, err := icdv1.MigrateICD(ctx, old)
					if err != nil {
						return err
					}
					if err = icdv1.InternStates(
						ctx,
						&ic,
						old,
						intern,
						note,
					); err != nil {
						return err
					}
					return s.resolver.icds.NewWriter(tx).Create(ctx, &ic)
				},
			).Run(ctx, tx, ins)
		},
	)
}

// WriteICDMigration returns the migration that moves the staged channels of each write
// config into targets of an ICD named after its task. A channel with enum values gets
// an enumeration.
func (s *Service) WriteICDMigration(names config.TaskNames) gorp.Migration {
	const key = "v63_kafka_write_icd"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			intern := s.writes.enumerations.NewWriter(tx).NewInterner().Intern
			return config.StagedMigration(
				key,
				v1.StagedChannelsKVPrefix,
				names,
				func(
					ctx context.Context,
					tx gorp.Tx,
					ins alamos.Instrumentation,
					task string,
					cfg *WriteConfig,
					staged v1.InlineWrite,
				) error {
					cfg.Inline = &staged
					ic, _, err := v1.ResolveWriteConfig(
						ctx,
						tx,
						s.writes.channels,
						task,
						cfg,
						intern,
						v1.NoteLift(ins, cfg.Key),
					)
					if err != nil {
						return err
					}
					return s.writes.icds.NewWriter(tx).Create(ctx, &ic)
				},
			).Run(ctx, tx, ins)
		},
	)
}
