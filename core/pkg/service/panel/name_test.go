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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	v6 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v6"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[panel.Key, *panel.Panel] {
	return svctestutil.Names[panel.Key, *panel.Panel]{
		DB:   db,
		Kind: "a panel",
		New: func(name string) *panel.Panel {
			return new(defaults.Fill(panel.Panel{
				Key: uuid.New(), Name: name, Project: &proj.Key,
			}))
		},
		Name: func(e *panel.Panel) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *panel.Panel,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *panel.Panel,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, panel.NewSetAction(
				panel.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v6.NameMigration,
		EmptyName:            "Panel",
	}
})
