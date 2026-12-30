// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a secret grant, which is the current format.
// Its migration gives each version 0 grant an empty command.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/secret/grant/versions/v0"
)

// Migration lifts stored grants from v0 to v1. A v0 grant gets an empty command, which
// no redeem can spend, because a redeem must name a task.
var Migration = migrate.NewEntry(
	"v63_grant_command",
	func(ctx context.Context, old v0.Grant) (Grant, error) {
		g, err := autoMigrateGrant(ctx, old)
		if err != nil {
			return Grant{}, err
		}
		g.Expires = old.ExpiresAt
		return g, nil
	},
)
