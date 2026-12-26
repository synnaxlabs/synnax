// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	apipanel "github.com/synnaxlabs/synnax/pkg/api/panel"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Create with a taken name", func() {
	apitestutil.ItRenamesIfTaken(func(
		ctx context.Context,
		name string,
		renameIfTaken bool,
	) (string, error) {
		u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "user-" + uuid.New().String(),
		}))
		MustSucceed(rbactestutil.Grant(
			ctx, db, rbacSvc, userSvc, u.Key, access.AllActions,
			resource.ID{Type: resource.TypePanel},
			resource.ID{Type: resource.TypeProject},
		))
		res, err := create(apitestutil.AuthedCtx(ctx, u), apipanel.CreateRequest{
			Panels:        []panel.Panel{{Name: name, Project: &proj.Key}},
			RenameIfTaken: renameIfTaken,
		})
		if err != nil {
			return "", err
		}
		return res.Panels[0].Name, nil
	})
})
