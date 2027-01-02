// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[lineplot.Key, *lineplot.LinePlot] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[lineplot.Key, *lineplot.LinePlot]{
		Tx: tx,
		New: func(name string, h handle.Handle) *lineplot.LinePlot {
			return new(defaults.Fill(lineplot.LinePlot{
				Key: uuid.New(), Name: name, Handle: h, Project: &proj.Key,
			}))
		},
		Handle: func(e *lineplot.LinePlot) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *lineplot.LinePlot, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key lineplot.Key,
			field string,
			value any,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, lineplot.NewSetAction(
				lineplot.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*lineplot.LinePlot, error) {
			match, err := lineplot.MatchWhere(lineplot.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []lineplot.LinePlot
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
