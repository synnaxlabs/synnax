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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[table.Key, *table.Table] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[table.Key, *table.Table]{
		Tx: tx,
		New: func(name string, h handle.Handle) *table.Table {
			return new(defaults.Fill(table.Table{
				Key: uuid.New(), Name: name, Handle: h, Project: &proj.Key,
			}))
		},
		Handle: func(e *table.Table) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *table.Table, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key table.Key,
			field string,
			value any,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, table.NewSetAction(
				table.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*table.Table, error) {
			match, err := table.MatchWhere(table.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []table.Table
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
