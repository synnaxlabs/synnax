// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[enumeration.Key, *enumeration.Enumeration] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[enumeration.Key, *enumeration.Enumeration]{
		Tx: tx,
		New: func(name string, h handle.Handle) *enumeration.Enumeration {
			return &enumeration.Enumeration{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *enumeration.Enumeration) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *enumeration.Enumeration, rename bool) error {
			return createOne(ctx, svc.NewWriter(tx).WithRenameIfTaken(rename), e)
		},
		Set: func(
			ctx context.Context,
			key enumeration.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, enumeration.NewSetAction(
				enumeration.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*enumeration.Enumeration, error) {
			match, err := enumeration.MatchWhere(enumeration.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []enumeration.Enumeration
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
