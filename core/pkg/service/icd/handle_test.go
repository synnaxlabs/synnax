// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[icd.Key, *icd.ICD] {
	// The suite holds a transaction of its own DB in each spec.
	db := openDB()
	svc, _ := openService(ctx, db, imex.NewService())
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[icd.Key, *icd.ICD]{
		Tx: tx,
		New: func(name string, h handle.Handle) *icd.ICD {
			return &icd.ICD{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *icd.ICD) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *icd.ICD, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key icd.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, icd.NewSetAction(
				icd.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*icd.ICD, error) {
			match, err := icd.MatchWhere(icd.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []icd.ICD
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
