// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[group.Key, *group.Group] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB: db, NameRules: nameRules,
	}))
	return svctestutil.Names[group.Key, *group.Group]{
		DB:   db,
		Kind: "a palette",
		New: func(name string) *group.Group {
			return &group.Group{Key: uuid.New(), Name: name, Scope: resource.TypeColor}
		},
		Name: func(g *group.Group) string { return g.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			g *group.Group,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, g)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			g *group.Group,
			name string,
		) error {
			return svc.NewWriter(tx).Rename(ctx, g.Key, name)
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
	}
})
