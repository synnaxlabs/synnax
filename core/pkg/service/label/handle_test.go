// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package label_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[label.Key, *label.Label] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[label.Key, *label.Label]{
		Tx: tx,
		New: func(name string, h handle.Handle) *label.Label {
			return &label.Label{
				Key:    uuid.New(),
				Name:   name,
				Handle: h,
				Color:  fixed("#000000"),
			}
		},
		Handle: func(e *label.Label) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *label.Label, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key label.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, label.NewSetAction(
				label.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*label.Label, error) {
			match, err := label.MatchWhere(label.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []label.Label
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
