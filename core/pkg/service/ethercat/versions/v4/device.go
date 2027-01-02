// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"
	"uuid"

	slave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/versions/v0"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
)

// typedKey returns the key that the device cutover gives the slave with the legacy
// key, or nil for a blank legacy key.
func typedKey(key string) *slave.Key {
	if key == "" {
		return nil
	}
	k := legacy.TypedKey(key)
	return &k
}

func migrateBaseReadChannelDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}

func migrateBaseWriteChannelDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}

func migrateSlaveStartupParametersDevice(_ context.Context, key string) *slave.Key {
	return typedKey(key)
}

// MigrateBaseReadChannel lifts a v3 read channel base to v4. It keys the slave by the
// key that the device cutover gives it.
func MigrateBaseReadChannel(
	ctx context.Context,
	old v3.BaseReadChannel,
) (BaseReadChannel, error) {
	return autoMigrateBaseReadChannel(ctx, old)
}

// MigrateBaseWriteChannel lifts a v3 write channel base to v4. It keys the slave by the
// key that the device cutover gives it.
func MigrateBaseWriteChannel(
	ctx context.Context,
	old v3.BaseWriteChannel,
) (BaseWriteChannel, error) {
	return autoMigrateBaseWriteChannel(ctx, old)
}

// MigrateSlaveStartupParameters lifts v3 startup parameters to v4. It keys the slave by
// the key that the device cutover gives it, and gives the entry a new key.
func MigrateSlaveStartupParameters(
	ctx context.Context,
	old v3.SlaveStartupParameters,
) (SlaveStartupParameters, error) {
	p, err := autoMigrateSlaveStartupParameters(ctx, old)
	if err != nil {
		return SlaveStartupParameters{}, err
	}
	p.Key = uuid.New().String()
	return p, nil
}
