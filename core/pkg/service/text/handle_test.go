// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[text.Key, *text.Style] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[text.Key, *text.Style]{
		Tx: tx,
		New: func(name string, h handle.Handle) *text.Style {
			return &text.Style{
				Key:  uuid.New(),
				Name: name, Handle: h,
				Size: 14, Weight: 400,
			}
		},
		Handle: func(e *text.Style) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *text.Style, rename bool) error {
			styles := []text.Style{*e}
			err := svc.NewWriter(tx).WithRenameIfTaken(rename).CreateMany(ctx, styles)
			*e = styles[0]
			return err
		},
		Set: func(
			ctx context.Context,
			key text.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, text.NewSetAction(
				text.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*text.Style, error) {
			match, err := text.MatchWhere(text.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []text.Style
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
	}
})
