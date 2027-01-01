// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the frozen version 3 format of the EtherCAT task configs. Migrations
// and task imports read it to upgrade older configs.
package v3

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
)

// MigrateReadChannel lifts a v2 read channel to v3. An entry channel applies no scale.
func MigrateReadChannel(ctx context.Context, old v2.ReadChannel) (ReadChannel, error) {
	ch, err := autoMigrateReadChannel(ctx, old)
	if err != nil {
		return ReadChannel{}, err
	}
	if entry, ok := ch.Variant.(EntryReadChannel); ok {
		entry.Scale = task.Scale{Variant: task.NoneScale{}}
		ch.Variant = entry
	}
	return ch, nil
}

// MigrateReadConfig lifts a v2 read config to v3.
func MigrateReadConfig(ctx context.Context, old v2.ReadConfig) (ReadConfig, error) {
	return autoMigrateReadConfig(ctx, old)
}

// ReadMigration lifts stored read configs to v3.
var ReadMigration = migrate.NewEntry("v61_ethercat_read_scale", MigrateReadConfig)

// MigrateWriteChannel lifts a v2 write channel to v3. An entry channel gets a stop
// value of 0.
func MigrateWriteChannel(
	ctx context.Context,
	old v2.WriteChannel,
) (WriteChannel, error) {
	return autoMigrateWriteChannel(ctx, old)
}

// MigrateWriteConfig lifts a v2 write config to v3.
func MigrateWriteConfig(ctx context.Context, old v2.WriteConfig) (WriteConfig, error) {
	return autoMigrateWriteConfig(ctx, old)
}

// WriteMigration lifts stored write configs to v3.
var WriteMigration = migrate.NewEntry(
	"v61_ethercat_write_stop_value",
	MigrateWriteConfig,
)
