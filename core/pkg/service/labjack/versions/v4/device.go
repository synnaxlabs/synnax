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
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	"go.uber.org/zap"
)

// MigrateReadChannel lifts a v3 read channel to v4, without its scale.
func MigrateReadChannel(ctx context.Context, old v3.ReadChannel) (ReadChannel, error) {
	return autoMigrateReadChannel(ctx, old)
}

// MigrateWriteChannel lifts a v3 write channel to v4, where an analog one can take a
// scale.
func MigrateWriteChannel(
	ctx context.Context,
	old v3.WriteChannel,
) (WriteChannel, error) {
	return autoMigrateWriteChannel(ctx, old)
}

// inlineScales returns the scales of the channels of old, or nil when it has none.
func inlineScales(old v3.ReadConfig) *scale.InlineList {
	var l scale.InlineList
	for _, ch := range old.Channels {
		switch v := ch.Variant.(type) {
		case v3.AnalogReadChannel:
			l.Add(v.Key, v.Scale)
		case v3.ThermocoupleReadChannel:
			l.Add(v.Key, v.Scale)
		}
	}
	return l.OrNil()
}

// MigrateReadConfig lifts a v3 read config to v4. It keys the device by the key that
// the device cutover gives it, moves the scale of each channel to Inline, and changes
// the channels to the ones that the model of the device reads (see FitReadConfig). ctx
// must carry WithModels or WithFitDeferred.
func MigrateReadConfig(ctx context.Context, old v3.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil {
		return ReadConfig{}, err
	}
	cfg.Inline = inlineScales(old)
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

// StagedScalesKVPrefix is the KV key prefix under which StageScalesMigration stages the
// scales of each read config. The rest of the key is the config key as a string.
const StagedScalesKVPrefix = "sy_labjack_read_staged_scales/"

// StageScalesMigration stages the scales of stored v3 read configs, which the migration
// of NewReadMigration drops. It must run before that migration.
var StageScalesMigration = scale.NewStageMigration[v3.ReadConfig](
	"v63_labjack_read_stage_scales",
	StagedScalesKVPrefix,
	inlineScales,
)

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
