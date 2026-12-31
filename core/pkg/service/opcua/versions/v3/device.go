// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the version 3 format of the OPC UA task configs, which is the
// current format. It migrates version 2 configs to it.
package v3

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	server "github.com/synnaxlabs/synnax/pkg/service/opcua/server/versions/v0"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/x/telem"
)

// MigrateReadConfig lifts a v2 read config to v3. It keys the server by the key that
// the device cutover gives it. When the task reads another enabled channel, the first
// enabled channel marked as the index becomes the time node of the task and leaves the
// channels. A task that reads only its index keeps it as a channel. A disabled channel
// marked as the index stays, with no Synnax channel, so its node is kept.
func MigrateReadConfig(ctx context.Context, old v2.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil {
		return ReadConfig{}, err
	}
	migrated := cfg.Channels
	cfg.Channels = nil
	enabled := 0
	for _, ch := range old.Channels {
		if !ch.Disabled {
			enabled++
		}
	}
	for i, ch := range old.Channels {
		next := migrated[i]
		switch {
		case !ch.IsIndex:
		case ch.Disabled:
			next.Channel = 0
		case cfg.Time == nil && enabled > 1:
			cfg.Time = &TimeNode{
				NodeID:   ch.NodeID,
				NodeName: ch.NodeName,
				Field:    ch.Field,
			}
			continue
		}
		cfg.Channels = append(cfg.Channels, next)
	}
	return cfg, nil
}

// MigrateBaseChannel lifts the shared fields of a v2 channel to v3. It drops the data
// type of a channel that a script made with none. The clients then stored float32, and
// the Driver used the type of the channel. Such an entry has no node name, which the
// Console always stores.
func MigrateBaseChannel(ctx context.Context, old v2.BaseChannel) (BaseChannel, error) {
	ch, err := autoMigrateBaseChannel(ctx, old)
	if old.DataType != "" && (old.NodeName != "" || old.DataType != telem.Float32T) {
		ch.DataType = &old.DataType
	}
	return ch, err
}

// MigrateReadChannel lifts a v2 read channel to v3. It drops the index flag, which
// MigrateReadConfig reads.
func MigrateReadChannel(ctx context.Context, old v2.ReadChannel) (ReadChannel, error) {
	return autoMigrateReadChannel(ctx, old)
}

// MigrateWriteConfig lifts a v2 write config to v3. It keys the server by the key that
// the device cutover gives it.
func MigrateWriteConfig(ctx context.Context, old v2.WriteConfig) (WriteConfig, error) {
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

const migrationKey = "v63_opcua_task_v3"

// ReadMigration lifts stored read configs to v3.
var ReadMigration = migrate.NewEntry(migrationKey, MigrateReadConfig)

// WriteMigration lifts stored write configs to v3.
var WriteMigration = migrate.NewEntry(migrationKey, MigrateWriteConfig)
