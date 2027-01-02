// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[color.Key, *color.Named] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB:    db,
		Group: channeltestutil.OpenGroups(ctx, db),
	}))
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[color.Key, *color.Named]{
		Tx: tx,
		New: func(name string, h handle.Handle) *color.Named {
			return &color.Named{
				Key:  uuid.New(),
				Name: name, Handle: h,
				Light: xcolor.Color{A: 255},
			}
		},
		Handle: func(e *color.Named) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *color.Named, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key color.Key,
			field string,
			value any,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, color.NewSetAction(
				color.SetPayload{Path: []string{field}, Value: value},
			))
			return err
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*color.Named, error) {
			match, err := color.MatchWhere(color.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []color.Named
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
