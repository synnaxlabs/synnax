// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package view_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apiview "github.com/synnaxlabs/synnax/pkg/api/view"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createView(ctx SpecContext) view.View {
	GinkgoHelper()
	v := view.View{Variant: view.RangeView{
		Name:   "Before",
		Sort:   view.RangeSortNewest,
		Layout: view.RangeLayoutTree,
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.View.NewWriter(tx).Create(ctx, &v)
	})).To(Succeed())
	return v
}

// exists returns whether a view has key.
func exists(ctx SpecContext, key view.Key) bool {
	GinkgoHelper()
	return MustSucceed(svc.View.NewRetrieve().
		Where(view.MatchKeys(key)).
		Exists(ctx, db))
}

func retrieveView(ctx SpecContext, key view.Key) view.View {
	GinkgoHelper()
	var v view.View
	Expect(svc.View.NewRetrieve().
		Where(view.MatchKeys(key)).
		Entry(&v).
		Exec(ctx, db)).To(Succeed())
	return v
}

var _ = Describe("Create", func() {
	Describe("With an idempotency key", func() {
		var (
			u       user.User
			key     string
			viewKey uuid.UUID
		)
		BeforeEach(func(ctx SpecContext) {
			u = CreateUser(ctx, db, svc)
			views := resource.ID{Type: resource.TypeView}
			grantOn(ctx, u.ResourceID(), access.ActionCreate, views)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, views)
			key = uuid.New().String()
			viewKey = uuid.New()
		})
		send := func(ctx context.Context, name string) (apiview.CreateResponse, error) {
			return create(KeyedCtx(AuthedCtx(ctx, u), key), apiview.CreateRequest{
				Views: []view.View{view.View{Variant: view.RangeView{
					Name:   name,
					Sort:   view.RangeSortNewest,
					Layout: view.RangeLayoutTree,
				}}.WithKey(viewKey)},
			})
		}

		It("Should return the same view for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, key))
			second := MustSucceed(send(ctx, key))
			Expect(second.Views).To(HaveLen(1))
			Expect(second.Views[0].GorpKey()).To(Equal(first.Views[0].GorpKey()))
		})

		It("Should send no broadcast for a retry", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			rec := &Recorder[view.Key, view.Action]{}
			DeferCleanup(svc.View.Actions().OnChange(rec.Record))
			MustSucceed(send(ctx, key))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should return a not found error for a deleted view", func(
			ctx SpecContext,
		) {
			first := MustSucceed(send(ctx, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.View.NewWriter(tx).Delete(ctx, first.Views[0].GorpKey())
			})).To(Succeed())
			Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should deny a retry without retrieve on the view", func(
			ctx SpecContext,
		) {
			u = CreateUser(ctx, db, svc)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, resource.ID{
				Type: resource.TypeView,
			})
			first := MustSucceed(send(ctx, key))
			Expect(send(ctx, key)).Error().To(
				Denied(u, access.ActionRetrieve, first.Views[0].ResourceID()),
			)
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, key))
			Expect(send(ctx, "other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	newView := func() view.View {
		return view.View{Variant: view.RangeView{
			Name:   "Created",
			Sort:   view.RangeSortNewest,
			Layout: view.RangeLayoutTree,
		}}.WithKey(uuid.New())
	}
	It(
		"Should stamp the dispatch key onto the create broadcast",
		func(ctx SpecContext) {
			u := CreateUser(ctx, db, svc)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, resource.ID{
				Type: resource.TypeView,
			})
			rec := &Recorder[view.Key, view.Action]{}
			DeferCleanup(svc.View.Actions().OnChange(rec.Record))
			MustSucceed(create(AuthedCtx(ctx, u), apiview.CreateRequest{
				Views:       []view.View{newView()},
				DispatchKey: "dk-create",
			}))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		},
	)
	It("Should create the view with create on views", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := newView()
		grantOn(ctx, u.ResourceID(), access.ActionCreate, resource.ID{
			Type: resource.TypeView,
		})
		res := MustSucceed(create(AuthedCtx(ctx, u), apiview.CreateRequest{
			Views: []view.View{v},
		}))
		Expect(res.Views).To(HaveLen(1))
		Expect(retrieveView(ctx, v.GorpKey()).Base().Name).To(Equal("Created"))
	})
	It("Should reject the request without create on the view", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := newView()
		Expect(create(AuthedCtx(ctx, u), apiview.CreateRequest{
			Views: []view.View{v},
		})).Error().To(Denied(u, access.ActionCreate, v.ResourceID()))
		Expect(exists(ctx, v.GorpKey())).To(BeFalse())
	})
	It("Should refuse a view whose key exists", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionCreate, resource.ID{
			Type: resource.TypeView,
		})
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, v.ResourceID())
		v.SetBase(view.Base{Key: v.GorpKey(), Name: "After"})
		Expect(create(AuthedCtx(ctx, u), apiview.CreateRequest{
			Views: []view.View{v},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("view %s already exists", v.GorpKey())),
		))
		Expect(retrieveView(ctx, v.GorpKey()).Base().Name).To(Equal("Before"))
	})
})

var _ = Describe("Delete", func() {
	It("Should delete the view with delete on it", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionDelete, v.ResourceID())
		MustSucceed(del(AuthedCtx(ctx, u), apiview.DeleteRequest{
			Keys: []view.Key{v.GorpKey()},
		}))
		Expect(exists(ctx, v.GorpKey())).To(BeFalse())
	})
	It("Should reject the request without delete on the view", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		Expect(del(AuthedCtx(ctx, u), apiview.DeleteRequest{
			Keys: []view.Key{v.GorpKey()},
		})).Error().To(Denied(u, access.ActionDelete, v.ResourceID()))
		Expect(exists(ctx, v.GorpKey())).To(BeTrue())
	})
	It("Should need no access to delete a key that matches no view", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		MustSucceed(del(AuthedCtx(ctx, u), apiview.DeleteRequest{
			Keys: []view.Key{uuid.New()},
		}))
	})
})

var _ = Describe("Dispatch", func() {
	rename := []view.Action{view.NewSetAction(view.SetPayload{
		Path:  []string{"name"},
		Value: "After",
	})}
	It("Should reject the request without update on the view", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apiview.DispatchRequest{Key: v.GorpKey(), Actions: rename},
		)).Error().To(Denied(u, access.ActionUpdate, v.ResourceID()))
		Expect(retrieveView(ctx, v.GorpKey()).Base().Name).To(Equal("Before"))
	})
	It("Should apply the actions with update on the view", func(ctx SpecContext) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionUpdate, v.ResourceID())
		MustSucceed(dispatch(
			AuthedCtx(ctx, u),
			apiview.DispatchRequest{Key: v.GorpKey(), Actions: rename},
		))
		Expect(retrieveView(ctx, v.GorpKey()).Base().Name).To(Equal("After"))
	})
})

var _ = Describe("Retrieve", func() {
	keysOf := func(res apiview.RetrieveResponse) []view.Key {
		keys := make([]view.Key, len(res.Views))
		for i, v := range res.Views {
			keys[i] = v.GorpKey()
		}
		return keys
	}
	byKeys := func(keys ...view.Key) apiview.RetrieveRequest {
		return apiview.RetrieveRequest{
			Where: &view.Where{Key: &filter.Set[view.Key]{In: keys}},
		}
	}

	It("Should return the named views that the subject can retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		v := createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionRetrieve, v.ResourceID())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), byKeys(v.GorpKey())))
		Expect(keysOf(res)).To(Equal([]view.Key{v.GorpKey()}))
	})

	It("Should deny a named view that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		allowed, denied := createView(ctx), createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionRetrieve, allowed.ResourceID())
		Expect(retrieve(
			AuthedCtx(ctx, u),
			byKeys(allowed.GorpKey(), denied.GorpKey()),
		)).Error().To(MatchError(access.Denied(
			rbactestutil.Subject(u.ResourceID()),
			access.ActionRetrieve,
			denied.ResourceID(),
		).Error()))
	})

	It("Should leave out matched views that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		allowed, denied := createView(ctx), createView(ctx)
		grantOn(ctx, u.ResourceID(), access.ActionRetrieve, allowed.ResourceID())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiview.RetrieveRequest{
			Where: &view.Where{Or: []view.Where{
				{Key: &filter.Set[view.Key]{Eq: new(allowed.GorpKey())}},
				{Key: &filter.Set[view.Key]{Eq: new(denied.GorpKey())}},
			}},
		}))
		Expect(keysOf(res)).To(Equal([]view.Key{allowed.GorpKey()}))
	})
})
