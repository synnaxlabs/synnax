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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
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
	return svctestutil.Handles[label.Key, *label.Label]{
		DB: db,
		New: func(name string, h handle.Handle) *label.Label {
			return &label.Label{
				Key: uuid.New(), Name: name, Handle: h, Color: fixed("#000000"),
			}
		},
		Handle: func(e *label.Label) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, tx gorp.Tx, e *label.Label) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		Stored: func(
			ctx context.Context,
			tx gorp.Tx,
			key label.Key,
		) (*label.Label, error) {
			var e label.Label
			err := svc.NewRetrieve().
				Where(label.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, tx)
			return &e, err
		},
		FillHandles: svc.FillHandles,
	}
})
