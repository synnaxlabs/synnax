// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of the LabJack task configs, which is the
// current format. It migrates version 3 configs to it and reconciles stored read
// channels.
package v4

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	device "github.com/synnaxlabs/synnax/pkg/service/labjack/device/versions/v0"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"go.uber.org/zap"
)

// MigrateReadConfig lifts a v3 read config to v4. It keys the device by the key that
// the device cutover gives it, and changes the channels to the ones that the model of
// the device reads (see FitReadConfig). ctx must carry WithModels or WithFitDeferred.
func MigrateReadConfig(ctx context.Context, old v3.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil {
		return ReadConfig{}, err
	}
	v, err := modelsOf(ctx)
	if err != nil {
		return ReadConfig{}, err
	}
	if v.deferred {
		return cfg, nil
	}
	losses, err := FitReadConfig(ctx, &cfg, v.models)
	if err != nil {
		return ReadConfig{}, err
	}
	for _, loss := range losses {
		v.ins.L.Warn(
			"changed a LabJack read channel to fit the model of its device",
			zap.Stringer("config", cfg.Key),
			zap.String("channel", loss.Channel),
			zap.String("change", loss.Message),
		)
	}
	return cfg, nil
}

// MigrateWriteConfig lifts a v3 write config to v4. It keys the device by the key that
// the device cutover gives it.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	if err != nil {
		return WriteConfig{}, err
	}
	cfg.PersistConfig = old.PersistConfig
	cfg.Device = typedKey(old.Device)
	return cfg, nil
}

// typedKey returns the key that the device cutover gives the device with the legacy
// key, or nil for a blank legacy key.
func typedKey(key string) *device.Key {
	if key == "" {
		return nil
	}
	k := legacy.TypedKey(key)
	return &k
}

func migrateReadConfigDevice(_ context.Context, key string) *device.Key {
	return typedKey(key)
}

const migrationKey = "v62_labjack_task_v4"

var readMigration = migrate.NewEntry(migrationKey, MigrateReadConfig)

// NewReadMigration lifts stored read configs to v4. It reads the model of each device
// through the Models that open returns for the migration's transaction.
func NewReadMigration(open func(tx gorp.Tx) Models) gorp.Migration {
	return migrate.New(
		migrationKey,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			return readMigration.Run(WithModels(ctx, open(tx), ins), tx, ins)
		},
	)
}

// WriteMigration lifts stored write configs to v4.
var WriteMigration = migrate.NewEntry(migrationKey, MigrateWriteConfig)
