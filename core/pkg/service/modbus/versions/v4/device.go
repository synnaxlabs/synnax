// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of the Modbus task configs, which is the
// current format. It migrates version 3 configs to it.
package v4

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	server "github.com/synnaxlabs/synnax/pkg/service/modbus/server/versions/v0"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
)

// MigrateReadChannel lifts a v3 read channel to v4, with no scale.
func MigrateReadChannel(ctx context.Context, old v3.ReadChannel) (ReadChannel, error) {
	return autoMigrateReadChannel(ctx, old)
}

// MigrateReadConfig lifts a v3 read config to v4. It keys the server by the key that
// the device cutover gives it.
func MigrateReadConfig(ctx context.Context, old v3.ReadConfig) (ReadConfig, error) {
	return autoMigrateReadConfig(ctx, old)
}

// MigrateWriteConfig lifts a v3 write config to v4. It keys the server by the key that
// the device cutover gives it.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	if err != nil {
		return WriteConfig{}, err
	}
	cfg.StartConfig = old.StartConfig
	cfg.Device = typedKey(old.Device)
	return cfg, nil
}

// typedKey returns the key that the device cutover gives the device with the legacy
// key, or nil for a blank legacy key.
func typedKey(key string) *server.Key {
	if key == "" {
		return nil
	}
	k := legacy.TypedKey(key)
	return &k
}

func migrateReadConfigDevice(_ context.Context, key string) *server.Key {
	return typedKey(key)
}

const migrationKey = "v63_modbus_task_v4"

// ReadMigration lifts stored read configs to v4.
var ReadMigration = migrate.NewEntry(migrationKey, MigrateReadConfig)

// WriteMigration lifts stored write configs to v4.
var WriteMigration = migrate.NewEntry(migrationKey, MigrateWriteConfig)
