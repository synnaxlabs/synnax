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
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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
		SetHandle: func(ctx context.Context, key color.Key, h handle.Handle) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, color.NewSetAction(
				color.SetPayload{Path: []string{"handle"}, Value: h},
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

var _ = DescribeTable("Should say that a color of the same palette has",
	func(ctx SpecContext, second color.Named, message string) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups := channeltestutil.OpenGroups(ctx, db)
		svc := MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB:    db,
			Group: groups,
		}))
		tx := DeferClose(db.OpenTx())
		palette := group.Group{Name: "Fluids", Scope: resource.TypeColor}
		Expect(groups.NewWriter(tx).Create(ctx, &palette)).To(Succeed())
		first := color.Named{
			Name: "Oxygen", Handle: "oxygen", Group: &palette.Key,
			Light: xcolor.Color{A: 255},
		}
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &first)).To(Succeed())
		second.Group, second.Light = first.Group, first.Light
		Expect(w.Create(ctx, &second)).To(MatchError(message))
	},
	Entry("a taken name", color.Named{Name: "Oxygen", Handle: "helium"},
		"name: a color named Oxygen already exists in the same palette"),
	Entry("a taken handle", color.Named{Name: "Helium", Handle: "oxygen"},
		"handle: a color with the handle oxygen already exists in the same palette"),
)
