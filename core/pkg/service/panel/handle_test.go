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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[panel.Key, *panel.Panel] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[panel.Key, *panel.Panel]{
		Tx: tx,
		New: func(name string, h handle.Handle) *panel.Panel {
			return new(defaults.Fill(panel.Panel{
				Key: uuid.New(), Name: name, Handle: h, Project: &proj.Key,
			}))
		},
		Handle: func(e *panel.Panel) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *panel.Panel, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key panel.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, panel.NewSetAction(
				panel.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*panel.Panel, error) {
			match, err := panel.MatchWhere(panel.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []panel.Panel
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
