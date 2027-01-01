// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds version 3 of the MQTT task config format, the current one. Its
// migrations lift v2 configs and stage the plain targets of each write config.
package v3

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
)

// MigrateReadEntry lifts a v2 read entry to v3, with no scale. A tag keeps its data
// type, which a person can have picked and the generated step drops. It has none when
// the stored one is empty.
func MigrateReadEntry(ctx context.Context, old v2.ReadEntry) (ReadEntry, error) {
	e, err := autoMigrateReadEntry(ctx, old)
	if err != nil {
		return ReadEntry{}, err
	}
	tag, isTag := e.Variant.(SparkplugReadEntry)
	stored, wasTag := old.Variant.(v2.SparkplugReadEntry)
	if isTag && wasTag && stored.DataType != "" {
		tag.DataType = &stored.DataType
		e.Variant = tag
	}
	return e, nil
}

// MigrateReadConfig lifts a v2 read config to v3. It keeps the inline entries, for
// ResolveReadConfig to add back with an ICD.
func MigrateReadConfig(ctx context.Context, old v2.ReadConfig) (ReadConfig, error) {
	cfg, err := autoMigrateReadConfig(ctx, old)
	if err != nil {
		return ReadConfig{}, err
	}
	cfg.Inline = old.Inline
	return cfg, nil
}

// ReadMigration lifts stored read configs from v2 to v3, so that a binding with an
// empty data type has none.
var ReadMigration = migrate.NewEntry(
	"v63_mqtt_read_binding_data_type",
	MigrateReadConfig,
)

// MigrateEdgeTag lifts a v2 edge tag to v3, which holds its command channel in one
// union. A command channel key wins over a name, as the Core read it. A name with no
// key is a command channel the Console creates at configure.
func MigrateEdgeTag(ctx context.Context, old v2.EdgeTag) (EdgeTag, error) {
	tag, err := autoMigrateEdgeTag(ctx, old)
	if err != nil {
		return EdgeTag{}, err
	}
	switch {
	case old.CommandChannel != 0:
		tag.Command.Variant = ChannelEdgeCommand{Channel: old.CommandChannel}
	case old.CommandChannelName != nil && *old.CommandChannelName != "":
		tag.Command.Variant = CreateEdgeCommand{Name: *old.CommandChannelName}
	default:
		tag.Command.Variant = NoneEdgeCommand{}
	}
	return tag, nil
}

// MigrateEdgeConfig lifts a v2 edge config to v3, which names the broker that the
// device move gives its device and holds the command channel of each tag in one union.
func MigrateEdgeConfig(ctx context.Context, old v2.EdgeConfig) (EdgeConfig, error) {
	return autoMigrateEdgeConfig(ctx, old)
}

// EdgeMigration lifts stored edge configs from v2 to v3.
var EdgeMigration = migrate.NewEntry(
	"v63_mqtt_edge_broker",
	MigrateEdgeConfig,
)
