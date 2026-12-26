// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	apipolicy "github.com/synnaxlabs/synnax/pkg/api/access/policy"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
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
			resource.ID{Type: resource.TypePolicy},
			resource.ID{Type: resource.TypeRole},
		)
		res, err := create(apitestutil.AuthedCtx(ctx, u), apipolicy.CreateRequest{
			Policies: []policy.Policy{{
				Role:    createRole(ctx).Key,
				Name:    name,
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}},
			RenameIfTaken: renameIfTaken,
		})
		if err != nil {
			return "", err
		}
		return res.Policies[0].Name, nil
	})
})
