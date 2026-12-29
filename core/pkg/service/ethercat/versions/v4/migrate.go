// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of the EtherCAT task configs, which is the
// current format. It migrates version 3 configs to it.
package v4

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp/migrate"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
)

// MigrateReadChannel lifts a v3 read channel to v4, without its scale. An entry channel
// with an empty data type gets none.
func MigrateReadChannel(ctx context.Context, old v3.ReadChannel) (ReadChannel, error) {
	ch, err := autoMigrateReadChannel(ctx, old)
	if err != nil {
		return ReadChannel{}, err
	}
	v, wasEntry := old.Variant.(v3.EntryReadChannel)
	if e, ok := ch.Variant.(EntryReadChannel); ok && wasEntry {
		e.DataType = lo.EmptyableToPtr(v.DataType)
		ch.Variant = e
	}
	return ch, nil
}

// MigrateReadConfig lifts a v3 read config to v4. It moves the scale of each channel to
// Inline.
func MigrateReadConfig(ctx context.Context, old v3.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil {
		return ReadConfig{}, err
	}
	cfg.Inline = inlineScales(old)
	return cfg, nil
}

// inlineScales returns the scales of the channels of old, or nil when it has none.
func inlineScales(old v3.ReadConfig) *scale.InlineList {
	var l scale.InlineList
	for _, ch := range old.Channels {
		if e, ok := ch.Variant.(v3.EntryReadChannel); ok {
			l.Add(e.Key, e.Scale)
		}
	}
	return l.OrNil()
}

// StagedScalesKVPrefix is the KV key prefix under which StageScalesMigration stages the
// scales of each read config. The rest of the key is the config key as a string.
const StagedScalesKVPrefix = "sy_ethercat_read_staged_scales/"

// StageScalesMigration stages the scales of stored v3 read configs, which ReadMigration
// drops. It must run before ReadMigration.
var StageScalesMigration = scale.NewStageMigration[v3.ReadConfig](
	"v63_ethercat_read_stage_scales",
	StagedScalesKVPrefix,
	inlineScales,
)

// ReadMigration lifts stored read configs to v4.
var ReadMigration = migrate.NewEntry("v63_ethercat_read_data_type", MigrateReadConfig)

// MigrateWriteChannel lifts a v3 write channel to v4. An entry channel with an empty
// data type gets none.
func MigrateWriteChannel(
	ctx context.Context,
	old v3.WriteChannel,
) (WriteChannel, error) {
	ch, err := autoMigrateWriteChannel(ctx, old)
	if err != nil {
		return WriteChannel{}, err
	}
	v, wasEntry := old.Variant.(v3.EntryWriteChannel)
	if e, ok := ch.Variant.(EntryWriteChannel); ok && wasEntry {
		e.DataType = lo.EmptyableToPtr(v.DataType)
		ch.Variant = e
	}
	return ch, nil
}

// MigrateWriteConfig lifts a v3 write config to v4.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	return autoMigrateWriteConfig(ctx, old)
}

// WriteMigration lifts stored write configs to v4.
var WriteMigration = migrate.NewEntry(
	"v63_ethercat_write_data_type",
	MigrateWriteConfig,
)
