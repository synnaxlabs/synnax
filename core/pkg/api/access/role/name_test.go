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
	apirole "github.com/synnaxlabs/synnax/pkg/api/access/role"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("Create with a taken name", func() {
	apitestutil.ItRenamesIfTaken(func(
		ctx context.Context,
		name string,
		renameIfTaken bool,
	) (string, error) {
		u := apitestutil.CreateUser(ctx, db, svc)
		apitestutil.Grant(
			ctx, db, svc, u, access.AllActions,
			resource.ID{Type: resource.TypeRole},
		)
		res, err := create(apitestutil.AuthedCtx(ctx, u), apirole.CreateRequest{
			Roles:         []role.Role{{Key: uuid.New(), Name: name}},
			RenameIfTaken: renameIfTaken,
		})
		if err != nil {
			return "", err
		}
		return res.Roles[0].Name, nil
	})
})
