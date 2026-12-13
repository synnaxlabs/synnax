// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of the Sift task configs, which is the current
// format. It migrates version 0 stream configs to it.
package v1

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
)

// MigrateStreamConfig lifts a v0 stream config into the v1 shape, which names the Sift
// environment that the device move gives its device.
func MigrateStreamConfig(
	ctx context.Context,
	old v0.StreamConfig,
) (StreamConfig, error) {
	return autoMigrateStreamConfig(ctx, old)
}

// StreamMigration lifts stored stream configs from v0 to v1.
var StreamMigration = migrate.NewEntry[uuid.UUID, uuid.UUID](
	"v63_sift_stream_environment",
	MigrateStreamConfig,
)
