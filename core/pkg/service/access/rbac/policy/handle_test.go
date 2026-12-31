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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[policy.Key, *policy.Policy] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[policy.Key, *policy.Policy]{
		Tx: tx,
		New: func(name string, h handle.Handle) *policy.Policy {
			return &policy.Policy{
				Key:  uuid.New(),
				Role: owner.Key,
				Name: name, Handle: h,
				Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
				Actions: []access.Action{access.ActionRetrieve},
			}
		},
		Handle: func(e *policy.Policy) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *policy.Policy, rename bool) error {
			return svc.NewWriter(tx, false).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key policy.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx, false).Apply(ctx, key, policy.NewSetAction(
				policy.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*policy.Policy, error) {
			match, err := policy.MatchWhere(policy.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []policy.Policy
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
