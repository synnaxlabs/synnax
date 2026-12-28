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

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// ICDMigration returns the migration that moves the staged records of each read config
// into an ICD named after its task. A field with enum values gets an enumeration. The
// channel of a disabled field goes to the legacy device, where DeviceMigration reads
// it.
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
					ic, _, err := v1.ResolveReadConfig(
						ctx,
						tx,
						s.resolver.channels,
						task,
						cfg,
						intern,
						v1.NoteLift(ins, cfg.Key),
					)
					if err != nil {
						return err
					}
					if err = storeDisabled(
						ctx,
						tx,
						cfg.Device,
						staged,
						ic,
					); err != nil {
						return err
					}
					return s.resolver.icds.NewWriter(tx).
						WithRenameIfTaken(true).
						Create(ctx, &ic)
				},
			).Run(ctx, tx, ins)
		},
	)
}

// storeDisabled adds the channel of each disabled field of staged to the read
// properties of the legacy device that becomes the cluster with key, in the form of
// legacyReads. The task binds no channel to such a field. It leaves out a time field.
// ic holds one message for each record of staged, in order.
func storeDisabled(
	ctx context.Context,
	tx gorp.Tx,
	key *cluster.Key,
	staged v1.InlineRead,
	ic icd.ICD,
) error {
	read := make(map[string]any)
	for i, r := range staged.Records {
		channels := make(map[string]any)
		for _, f := range r.Fields {
			if f.Disabled && f.Channel != 0 && f.Key != r.Index {
				channels[f.Pointer] = f.Channel
			}
		}
		if len(channels) > 0 {
			k := staged.Topic + "#" + r.RecordKey + "#" + ic.Messages[i].Key.String()
			read[k] = map[string]any{"channels": channels}
		}
	}
	if key == nil || len(read) == 0 {
		return nil
	}
	return gorp.NewUpdate[device.Key, *device.Device]().
		Where(gorp.Match[device.Key, *device.Device](func(
			_ gorp.Context, d *device.Device,
		) (bool, error) {
			return device.TypedKey(d.Key) == *key, nil
		})).
		Change(func(_ gorp.Context, d *device.Device) *device.Device {
			held, _ := d.Properties["read"].(map[string]any)
			d.Properties = lo.Assign(d.Properties, msgpack.EncodedJSON{
				"read": lo.Assign(held, read),
			})
			return d
		}).
		Exec(ctx, tx)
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
					return s.writes.icds.NewWriter(tx).
						WithRenameIfTaken(true).
						Create(ctx, &ic)
				},
			).Run(ctx, tx, ins)
		},
	)
}
