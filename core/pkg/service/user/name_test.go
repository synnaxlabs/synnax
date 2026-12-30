// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	v1 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v1"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[user.Key, *user.User] {
	return svctestutil.Names[user.Key, *user.User]{
		DB:          db,
		SharedNames: true,
		New: func(name string) *user.User {
			return &user.User{Key: uuid.New(), Name: name, Role: member}
		},
		Name: func(e *user.User) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *user.User, _ bool) error {
			_, err := svc.NewWriter(tx).Create(ctx, *e)
			return err
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *user.User, name string) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, user.NewSetAction(
				user.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NameMigration: v1.NameMigration,
		EmptyName:     "User",
	}
})
