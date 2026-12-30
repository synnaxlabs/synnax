// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package view_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[view.Key, *view.View] {
	svc := MustOpen(view.OpenService(ctx, view.ServiceConfig{DB: db}))
	return svctestutil.Names[view.Key, *view.View]{
		DB:          db,
		SharedNames: true,
		New: func(name string) *view.View {
			return &view.View{Variant: view.StatusView{
				Base: view.Base{Key: uuid.New(), Name: name},
				Sort: view.StatusSortSeverity,
			}}
		},
		Name: func(e *view.View) string { return e.Base().Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *view.View, _ bool) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *view.View, name string) error {
			return svc.NewWriter(tx).Apply(ctx, e.GorpKey(), view.NewSetAction(
				view.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NameMigration: v4.NameMigration,
		EmptyName:     "View",
	}
})
