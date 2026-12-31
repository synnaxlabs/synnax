// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openFolders opens a group service, and returns it with a transaction on its store.
func openFolders(ctx context.Context) (*group.Service, gorp.Tx) {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        db,
		NameRules: nameRules,
	}))
	return svc, DeferClose(db.OpenTx())
}

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[group.Key, *group.Group] {
	svc, tx := openFolders(ctx)
	w := svc.NewWriter(tx)
	return svctestutil.Handles[group.Key, *group.Group]{
		Tx: tx,
		New: func(name string, h handle.Handle) *group.Group {
			return &group.Group{
				Key: uuid.New(), Name: name, Handle: h, Scope: resource.TypeColor,
			}
		},
		Handle: func(g *group.Group) handle.Handle { return g.Handle },
		Create: func(ctx context.Context, e *group.Group, rename bool) error {
			return w.WithRenameIfTaken(rename).Create(ctx, e)
		},
		SetHandle: func(ctx context.Context, key group.Key, h handle.Handle) error {
			return w.Apply(ctx, key, group.NewSetAction(
				group.SetPayload{Path: []string{"handle"}, Value: h},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*group.Group, error) {
			match, err := group.MatchWhere(group.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var gs []group.Group
			err = svc.NewRetrieve().Where(match).Entries(&gs).Exec(ctx, tx)
			return lo.ToSlicePtr(gs), err
		},
		FillHandles: svc.FillHandles,
	}
})

var _ = Describe("Folder handles", func() {
	It("Should let folders of two scopes share a handle", func(ctx SpecContext) {
		svc, tx := openFolders(ctx)
		w := svc.NewWriter(tx)
		colors := group.Group{Name: "Stand 3", Scope: resource.TypeColor}
		symbols := group.Group{Name: "Stand 3", Scope: resource.TypeSchematicSymbol}
		Expect(w.Create(ctx, &colors)).To(Succeed())
		Expect(w.Create(ctx, &symbols)).To(Succeed())
		Expect(colors.Handle).To(Equal(handle.Handle("stand_3")))
		Expect(symbols.Handle).To(Equal(handle.Handle("stand_3")))
	})

	It("Should call the holder of a palette's handle a palette", func(ctx SpecContext) {
		svc, tx := openFolders(ctx)
		w := svc.NewWriter(tx)
		held := group.Group{Name: "Fluids", Handle: "fluids", Scope: resource.TypeColor}
		Expect(w.Create(ctx, &held)).To(Succeed())
		g := group.Group{Name: "Gases", Handle: "fluids", Scope: resource.TypeColor}
		Expect(w.Create(ctx, &g)).To(MatchError(
			"handle: a palette with the handle fluids already exists",
		))
	})

	It("Should call the holder of a folder's handle a folder", func(ctx SpecContext) {
		svc, tx := openFolders(ctx)
		w := svc.NewWriter(tx)
		scope := resource.TypeSchematicSymbol
		top := group.Group{Name: "Stand 3", Scope: scope}
		Expect(w.Create(ctx, &top)).To(Succeed())
		parent := new(top.ResourceID())
		held := group.Group{
			Name: "Valves", Handle: "valves", Scope: scope, Parent: parent,
		}
		Expect(w.Create(ctx, &held)).To(Succeed())
		g := group.Group{Name: "Pumps", Handle: "valves", Scope: scope, Parent: parent}
		Expect(w.Create(ctx, &g)).To(MatchError(
			"handle: a folder with the handle valves already exists in the same folder",
		))
	})

	It("Should leave the handle of a channel folder empty", func(ctx SpecContext) {
		svc, tx := openFolders(ctx)
		g := group.Group{Name: "Stand 3", Scope: resource.TypeChannel}
		Expect(svc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		Expect(svc.FillHandles(ctx, tx)).To(Succeed())
		reader := gorp.WrapReader[group.Key, *group.Group](tx)
		Expect(MustSucceed(reader.Get(ctx, g.Key)).Handle).To(BeEmpty())
	})
})
