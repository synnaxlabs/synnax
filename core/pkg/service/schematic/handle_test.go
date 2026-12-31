// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[schematic.Key, *schematic.Schematic] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[schematic.Key, *schematic.Schematic]{
		Tx: tx,
		New: func(name string, h handle.Handle) *schematic.Schematic {
			return &schematic.Schematic{
				Key:     uuid.New(),
				Name:    name,
				Handle:  h,
				Project: &proj.Key,
			}
		},
		Handle: func(e *schematic.Schematic) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *schematic.Schematic, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key schematic.Key,
			field string,
			value any,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, schematic.NewSetAction(
				schematic.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*schematic.Schematic, error) {
			match, err := schematic.MatchWhere(schematic.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []schematic.Schematic
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
