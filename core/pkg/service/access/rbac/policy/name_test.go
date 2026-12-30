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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	v2 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[policy.Key, *policy.Policy] {
	return svctestutil.Names[policy.Key, *policy.Policy]{
		DB:   db,
		Kind: "a policy",
		New: func(name string) *policy.Policy {
			return &policy.Policy{
				Key:     uuid.New(),
				Role:    owner.Key,
				Name:    name,
				Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
				Actions: []access.Action{access.ActionRetrieve},
			}
		},
		Name: func(e *policy.Policy) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *policy.Policy,
			rename bool,
		) error {
			return svc.NewWriter(tx, false).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *policy.Policy,
			name string,
		) error {
			return svc.NewWriter(tx, false).Apply(ctx, e.Key, policy.NewSetAction(
				policy.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v2.NameMigration,
		EmptyName:            "Policy",
	}
})
