// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
)

var _ = Describe("Create with a taken name", func() {
	apitestutil.ItRenamesIfTaken(func(
		ctx context.Context,
		name string,
		renameIfTaken bool,
	) (string, error) {
		u := apitestutil.CreateUser(ctx, node.DB, svc)
		apitestutil.Grant(
			ctx, node.DB, svc, u, access.AllActions,
			resource.ID{Type: resource.TypeTask},
			resource.ID{Type: resource.TypeStatus},
		)
		res, err := create(apitestutil.AuthedCtx(ctx, u), apitask.CreateRequest{
			Tasks:         []task.Task{{Name: name, Type: "labjack_read"}},
			RenameIfTaken: renameIfTaken,
		})
		if err != nil {
			return "", err
		}
		return res.Tasks[0].Name, nil
	})
})
