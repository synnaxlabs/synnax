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
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/handle"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[role.Key, *role.Role] {
	return svctestutil.Handles[role.Key, *role.Role]{
		DB: db,
		New: func(name string, h handle.Handle) *role.Role {
			return &role.Role{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *role.Role) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, tx gorp.Tx, e *role.Role) error {
			return svc.NewWriter(tx, false).Create(ctx, e)
		},
		Stored: func(
			ctx context.Context,
			tx gorp.Tx,
			key role.Key,
		) (*role.Role, error) {
			var e role.Role
			err := svc.NewRetrieve().
				Where(role.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, tx)
			return &e, err
		},
		FillHandles: svc.FillHandles,
	}
})
