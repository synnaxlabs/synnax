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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[role.Key, *role.Role] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[role.Key, *role.Role]{
		Tx: tx,
		New: func(name string, h handle.Handle) *role.Role {
			return &role.Role{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *role.Role) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *role.Role, rename bool) error {
			return svc.NewWriter(tx, false).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*role.Role, error) {
			match, err := role.MatchWhere(role.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []role.Role
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
