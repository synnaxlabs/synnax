// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	v0 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions/v0"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[role.Key, *role.Role] {
	return svctestutil.Names[role.Key, *role.Role]{
		DB:   db,
		Kind: "a role",
		New: func(name string) *role.Role {
			return &role.Role{Key: uuid.New(), Name: name}
		},
		Name: func(e *role.Role) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *role.Role, rename bool) error {
			return svc.NewWriter(tx, false).WithRenameIfTaken(rename).Create(ctx, e)
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v0.TrimNameMigration,
		EmptyName:            "Role",
	}
})
