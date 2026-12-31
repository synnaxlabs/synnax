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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// openFolders opens a group service, and returns it with a transaction on its store.
func openFolders(ctx context.Context) (*group.Service, gorp.Tx) {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB: db,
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
		Set: func(
			ctx context.Context,
			key group.Key,
			field string,
			value any,
		) error {
			return w.Apply(ctx, key, group.NewSetAction(
				group.SetPayload{Path: []string{field}, Value: value},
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

	Describe("Folders of channels", func() {
		var (
			svc *group.Service
			tx  gorp.Tx
		)
		BeforeEach(func(ctx SpecContext) { svc, tx = openFolders(ctx) })
		create := func(ctx context.Context, name string) group.Group {
			GinkgoHelper()
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(svc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
			return g
		}

		It("Should let two folders share a name, and number the second handle", func(
			ctx SpecContext,
		) {
			Expect(create(ctx, "Stand 3").Handle).To(Equal("stand_3"))
			Expect(create(ctx, "Stand 3").Handle).To(Equal("stand_3_2"))
		})

		It("Should keep the handle when the name changes", func(ctx SpecContext) {
			g := create(ctx, "Stand 3")
			Expect(setName(ctx, svc.NewWriter(tx), g.Key, "Fridge")).To(Succeed())
			var stored group.Group
			Expect(svc.NewRetrieve().Where(group.MatchKeys(g.Key)).Entry(&stored).
				Exec(ctx, tx)).To(Succeed())
			Expect(stored.Handle).To(Equal("stand_3"))
			Expect(stored.Name).To(Equal("Fridge"))
		})

		DescribeTable("Should refuse a change of a handle, as CheckHandle tells",
			func(ctx SpecContext, next string, refused OmegaMatcher) {
				create(ctx, "held")
				g := create(ctx, "live")
				Expect(svc.CheckHandle(ctx, tx, g.Key, next, nil)).To(refused)
				Expect(svc.NewWriter(tx).ChangeHandle(ctx, g.Key, next)).To(refused)
			},
			Entry("that a folder beside it holds", "held", MatchError(
				"handle: a group with the handle held already exists",
			)),
			Entry("that breaks the format", "Stand 3", MatchError(
				validate.ErrValidation,
			)),
			Entry("that is empty", "", MatchError(validate.ErrValidation)),
		)

		It("Should accept a free handle, and the one that the folder holds", func(
			ctx SpecContext,
		) {
			g := create(ctx, "live")
			for _, next := range []string{"live", "free"} {
				Expect(svc.CheckHandle(ctx, tx, g.Key, next, nil)).To(Succeed())
				Expect(svc.NewWriter(tx).ChangeHandle(ctx, g.Key, next)).To(Succeed())
			}
		})

		It("Should pass over a handle whose holder allowed refuses", func(
			ctx SpecContext,
		) {
			held, g := create(ctx, "held"), create(ctx, "live")
			var asked []resource.ID
			Expect(svc.CheckHandle(ctx, tx, g.Key, "held", func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{held.ResourceID()}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			create(ctx, "held")
			g, failed := create(ctx, "live"), errors.New("access check failed")
			Expect(svc.CheckHandle(ctx, tx, g.Key, "held", func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should fail to check a folder that does not exist", func(ctx SpecContext) {
			Expect(svc.CheckHandle(ctx, tx, uuid.New(), "free", nil)).
				To(MatchError(query.ErrNotFound))
		})
	})
})
