// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	v7 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v7"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[table.Key, *table.Table] {
	return svctestutil.Names[table.Key, *table.Table]{
		DB:   db,
		Kind: "a table",
		New: func(name string) *table.Table {
			return new(defaults.Fill(table.Table{
				Key: uuid.New(), Name: name, Project: &proj.Key,
			}))
		},
		Name: func(e *table.Table) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *table.Table,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *table.Table,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, table.NewSetAction(
				table.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v7.NameMigration,
		EmptyName:            "Table",
	}
})
