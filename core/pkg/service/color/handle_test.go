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
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	xcolor "github.com/synnaxlabs/x/color"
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
		Create: func(ctx context.Context, e *color.Named) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		SetHandle: func(ctx context.Context, key color.Key, h handle.Handle) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, color.NewSetAction(
				color.SetPayload{Path: []string{"handle"}, Value: h},
			))
			return err
		},
		FillHandles: svc.FillHandles,
	}
})
