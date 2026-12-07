// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 holds the version 2 format of a user, which is the current format. Its
// migration renames the root_user field of each version 1 user to root.
package v2

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v1 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v1"
)

// Migration copies each user's root_user flag into its root flag.
var Migration = migrate.NewEntry(
	"user_root",
	func(ctx context.Context, old v1.User) (User, error) {
		u, err := autoMigrateUser(ctx, old)
		if err != nil {
			return User{}, err
		}
		u.Root = old.RootUser
		return u, nil
	},
)
