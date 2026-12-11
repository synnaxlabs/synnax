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
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	createAction = []access.Action{access.ActionCreate}
	update       = []access.Action{access.ActionUpdate}
	remove       = []access.Action{access.ActionDelete}
	groups       = resource.ID{Type: resource.TypeGroup}
)

func retrieve(ctx SpecContext, key group.Key) group.Group {
	GinkgoHelper()
	var g group.Group
	Expect(svc.Group.NewRetrieve().
		Where(group.MatchKeys(key)).
		Entry(&g).
		Exec(ctx, db)).To(Succeed())
	return g
}

func exists(ctx SpecContext, key group.Key) bool {
	GinkgoHelper()
	return MustSucceed(svc.Group.NewRetrieve().
		Where(group.MatchKeys(key)).
		Exists(ctx, db))
}

func newGroup(ctx SpecContext, scope resource.Type, parent *group.Group) group.Group {
	GinkgoHelper()
	// Names in a channel group are unique, so each group takes its own.
	g := group.Group{Name: "group-" + uuid.New().String(), Scope: scope}
	if parent != nil {
		g.Parent = new(parent.ResourceID())
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Group.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func keys(gs []group.Group) []group.Key {
	out := make([]group.Key, len(gs))
	for i, g := range gs {
		out[i] = g.Key
	}
	return out
}

func ancestorsOf(keys ...group.Key) apigroup.RetrieveRequest {
	return apigroup.RetrieveRequest{Where: &group.Where{AncestorsOf: keys}}
}

var _ = Describe("Group", func() {
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var (
				u   user.User
				key string
			)
			BeforeEach(func(ctx SpecContext) {
				u = newUser(ctx, grant(
					[]access.Action{access.ActionCreate, access.ActionRetrieve},
					groups,
				))
				key = uuid.New().String()
			})
			send := func(
				ctx context.Context,
				name string,
			) (apigroup.CreateResponse, error) {
				return create(KeyedCtx(AuthedCtx(ctx, u), key), apigroup.CreateRequest{
					Groups: []group.Group{{Name: name, Scope: resource.TypeChannel}},
				})
			}

			It("Should return the same group for a retry", func(ctx SpecContext) {
				first := MustSucceed(send(ctx, key))
				second := MustSucceed(send(ctx, key))
				Expect(second.Groups).To(HaveLen(1))
				Expect(second.Groups[0].Key).To(Equal(first.Groups[0].Key))
				var stored []group.Group
				Expect(svc.Group.NewRetrieve().
					Where(group.MatchNames(key)).
					Entries(&stored).
					Exec(ctx, db)).To(Succeed())
				Expect(stored).To(HaveLen(1))
			})

			It("Should return a not found error for a deleted group", func(
				ctx SpecContext,
			) {
				first := MustSucceed(send(ctx, key))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Group.NewWriter(tx).Delete(ctx, first.Groups[0].Key)
				})).To(Succeed())
				Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				Expect(send(ctx, "other")).Error().
					To(MatchError(idempotency.ErrMismatch))
			})
		})

		It("Should need create access on the group", func(ctx SpecContext) {
			u := newUser(ctx)
			key := uuid.New()
			Expect(create(AuthedCtx(ctx, u), apigroup.CreateRequest{
				Groups: []group.Group{
					{Key: key, Name: "denied", Scope: resource.TypeChannel},
				},
			})).Error().To(Denied(u, access.ActionCreate, group.ResourceID(key)))
			Expect(exists(ctx, key)).To(BeFalse())
		})

		It("Should need update access on the parent", func(ctx SpecContext) {
			parent := newGroup(ctx, resource.TypeChannel, nil)
			u := newUser(ctx, grant(createAction, groups))
			Expect(create(AuthedCtx(ctx, u), apigroup.CreateRequest{
				Groups: []group.Group{
					{Name: "child", Parent: new(parent.ResourceID())},
				},
			})).Error().To(Denied(u, access.ActionUpdate, parent.ResourceID()))
		})

		It(
			"Should create a group under a parent the user can update",
			func(ctx SpecContext) {
				parent := newGroup(ctx, resource.TypeChannel, nil)
				u := newUser(
					ctx,
					grant(createAction, groups),
					grant(update, parent.ResourceID()),
				)
				res := MustSucceed(create(
					AuthedCtx(ctx, u),
					apigroup.CreateRequest{
						Groups: []group.Group{
							{Name: "child", Parent: new(parent.ResourceID())},
						},
					},
				))
				Expect(res.Groups).To(HaveLen(1))
				Expect(res.Groups[0].Parent).To(Equal(new(parent.ResourceID())))
				Expect(res.Groups[0].Scope).To(Equal(resource.TypeChannel))
			},
		)

		It("Should reject a request that holds no groups", func(ctx SpecContext) {
			u := newUser(ctx, grant(createAction, groups))
			Expect(create(AuthedCtx(ctx, u), apigroup.CreateRequest{})).
				Error().To(MatchError(validate.ErrRequired))
		})

		It("Should create every group in the request", func(ctx SpecContext) {
			u := newUser(ctx, grant(createAction, groups))
			res := MustSucceed(create(AuthedCtx(ctx, u), apigroup.CreateRequest{
				Groups: []group.Group{
					{Name: "first", Scope: resource.TypeChannel},
					{Name: "second", Scope: resource.TypeChannel},
				},
			}))
			Expect(res.Groups).To(HaveLen(2))
			for _, g := range res.Groups {
				Expect(retrieve(ctx, g.Key)).To(Equal(g))
			}
		})

		It("Should create no group when one in the request fails", func(
			ctx SpecContext,
		) {
			existing := newGroup(ctx, resource.TypeChannel, nil)
			u := newUser(ctx, grant(createAction, groups))
			key := uuid.New()
			Expect(create(AuthedCtx(ctx, u), apigroup.CreateRequest{
				Groups: []group.Group{
					{Key: key, Name: "new", Scope: resource.TypeChannel},
					{Key: existing.Key, Name: "taken", Scope: resource.TypeChannel},
				},
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(exists(ctx, key)).To(BeFalse())
		})

		It("Should refuse a group whose key exists", func(ctx SpecContext) {
			parent := newGroup(ctx, resource.TypeChannel, nil)
			g := newGroup(ctx, resource.TypeChannel, &parent)
			u := newUser(
				ctx,
				grant(createAction, groups),
				grant(update, g.ResourceID()),
			)
			Expect(create(
				AuthedCtx(ctx, u),
				apigroup.CreateRequest{
					Groups: []group.Group{
						{Key: g.Key, Name: "renamed", Scope: resource.TypeChannel},
					},
				},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("group %s already exists", g.Key)),
			))
			Expect(retrieve(ctx, g.Key)).To(Equal(g))
		})
	})

	Describe("Delete", func() {
		var parent, g group.Group
		BeforeEach(func(ctx SpecContext) {
			parent = newGroup(ctx, resource.TypeChannel, nil)
			g = newGroup(ctx, resource.TypeChannel, &parent)
		})
		deleteAs := func(
			ctx SpecContext,
			u user.User,
			keys ...group.Key,
		) (struct{}, error) {
			return del(AuthedCtx(ctx, u), apigroup.DeleteRequest{Keys: keys})
		}

		It("Should need delete access on the group", func(ctx SpecContext) {
			u := newUser(ctx, grant(update, parent.ResourceID()))
			Expect(deleteAs(ctx, u, g.Key)).
				Error().To(Denied(u, access.ActionDelete, g.ResourceID()))
			Expect(exists(ctx, g.Key)).To(BeTrue())
		})

		It("Should need update access on the parent", func(ctx SpecContext) {
			u := newUser(ctx, grant(remove, g.ResourceID()))
			Expect(deleteAs(ctx, u, g.Key)).
				Error().To(Denied(u, access.ActionUpdate, parent.ResourceID()))
			Expect(exists(ctx, g.Key)).To(BeTrue())
		})

		It(
			"Should delete a group with delete on it and update on its parent",
			func(ctx SpecContext) {
				u := newUser(
					ctx,
					grant(remove, g.ResourceID()),
					grant(update, parent.ResourceID()),
				)
				MustSucceed(deleteAs(ctx, u, g.Key))
				Expect(exists(ctx, g.Key)).To(BeFalse())
			},
		)

		It(
			"Should need delete access on a nested group that it deletes",
			func(ctx SpecContext) {
				nested := newGroup(ctx, resource.TypeChannel, &g)
				u := newUser(
					ctx,
					grant(remove, g.ResourceID()),
					grant(update, parent.ResourceID(), g.ResourceID()),
				)
				Expect(deleteAs(ctx, u, g.Key, nested.Key)).
					Error().To(Denied(u, access.ActionDelete, nested.ResourceID()))
				Expect(exists(ctx, nested.Key)).To(BeTrue())
			},
		)
	})

	Describe("Dispatch rename", func() {
		var (
			g       group.Group
			renamed string
		)
		BeforeEach(func(ctx SpecContext) {
			g = newGroup(ctx, resource.TypeChannel, nil)
			// Names in a channel group are unique, so each rename takes its own.
			renamed = "renamed-" + uuid.New().String()
		})
		renameAs := func(ctx SpecContext, u user.User) (apigroup.DispatchResponse, error) {
			return dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key: g.Key,
				Actions: []group.Action{group.NewSetAction(group.SetPayload{
					Path:  []string{"name"},
					Value: renamed,
				})},
			})
		}

		It("Should need update access on the group", func(ctx SpecContext) {
			u := newUser(ctx)
			Expect(renameAs(ctx, u)).
				Error().To(Denied(u, access.ActionUpdate, g.ResourceID()))
			Expect(retrieve(ctx, g.Key).Name).To(Equal(g.Name))
		})

		It("Should rename a group the user can update", func(ctx SpecContext) {
			u := newUser(ctx, grant(update, g.ResourceID()))
			MustSucceed(renameAs(ctx, u))
			Expect(retrieve(ctx, g.Key).Name).To(Equal(renamed))
		})
	})

	Describe("Dispatch set parent", func() {
		var source, dest, moved group.Group
		BeforeEach(func(ctx SpecContext) {
			source = newGroup(ctx, resource.TypeChannel, nil)
			dest = newGroup(ctx, resource.TypeChannel, nil)
			moved = newGroup(ctx, resource.TypeChannel, &source)
		})
		setParentAs := func(ctx SpecContext, u user.User) (apigroup.DispatchResponse, error) {
			return dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key: moved.Key,
				Actions: []group.Action{group.NewSetParentAction(
					group.SetParentPayload{Parent: new(dest.ResourceID())},
				)},
			})
		}

		It("Should need update access on the destination", func(ctx SpecContext) {
			u := newUser(ctx, grant(update, moved.ResourceID(), source.ResourceID()))
			Expect(setParentAs(ctx, u)).
				Error().To(Denied(u, access.ActionUpdate, dest.ResourceID()))
		})

		It("Should need update access on the source parent", func(ctx SpecContext) {
			u := newUser(ctx, grant(update, moved.ResourceID(), dest.ResourceID()))
			Expect(setParentAs(ctx, u)).
				Error().To(Denied(u, access.ActionUpdate, source.ResourceID()))
		})

		It(
			"Should move a group when the user can update the group and both parents",
			func(ctx SpecContext) {
				u := newUser(ctx, grant(
					update,
					moved.ResourceID(),
					source.ResourceID(),
					dest.ResourceID(),
				))
				MustSucceed(setParentAs(ctx, u))
				Expect(retrieve(ctx, moved.Key).Parent).
					To(Equal(new(dest.ResourceID())))
			},
		)
	})

	Describe("Dispatch set parent to another project", func() {
		var (
			from, to             project.Project
			source, dest, nested group.Group
			sc                   schematic.Schematic
		)
		BeforeEach(func(ctx SpecContext) {
			from, to = project.Project{Name: "From"}, project.Project{Name: "To"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &from)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &to)
			})).To(Succeed())
			source = group.Group{Name: "source", Parent: new(from.ResourceID())}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Group.NewWriter(tx).Create(ctx, &source)
			})).To(Succeed())
			dest = group.Group{Name: "dest", Parent: new(to.ResourceID())}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Group.NewWriter(tx).Create(ctx, &dest)
			})).To(Succeed())
			nested = newGroup(ctx, resource.TypeProject, &source)
		})
		groupIDs := func() []resource.ID {
			return []resource.ID{
				nested.ResourceID(),
				source.ResourceID(),
				dest.ResourceID(),
			}
		}
		move := func(ctx SpecContext, u user.User) (apigroup.DispatchResponse, error) {
			return dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key: nested.Key,
				Actions: []group.Action{group.NewSetParentAction(
					group.SetParentPayload{Parent: new(dest.ResourceID())},
				)},
			})
		}

		It(
			"Should move an empty group with update on the groups alone",
			func(ctx SpecContext) {
				u := newUser(ctx, grant(update, groupIDs()...))
				MustSucceed(move(ctx, u))
				Expect(retrieve(ctx, nested.Key).Parent).
					To(Equal(new(dest.ResourceID())))
			},
		)

		Context("Holding a schematic", func() {
			BeforeEach(func(ctx SpecContext) {
				sc = schematic.Schematic{
					Name:    "moved",
					Project: &from.Key,
					Group:   &nested.Key,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Schematic.NewWriter(tx).Create(ctx, &sc)
				})).To(Succeed())
			})

			DescribeTable(
				"Should refuse the move and keep the schematic in its project",
				func(ctx SpecContext, refusedOn func() resource.ID) {
					objects := append(
						groupIDs(),
						from.ResourceID(),
						to.ResourceID(),
						sc.ResourceID(),
					)
					refused := refusedOn()
					u := newUser(ctx, grant(update, lo.Without(objects, refused)...))
					Expect(move(ctx, u)).
						Error().To(Denied(u, access.ActionUpdate, refused))
					var stored schematic.Schematic
					Expect(svc.Schematic.NewRetrieve().
						Where(schematic.MatchKeys(sc.Key)).
						Entry(&stored).
						Exec(ctx, db)).To(Succeed())
					Expect(stored.Project).To(Equal(&from.Key))
				},
				Entry("without update on the schematic", func() resource.ID {
					return sc.ResourceID()
				}),
				Entry("without update on the source project", func() resource.ID {
					return from.ResourceID()
				}),
				Entry(
					"without update on the destination project",
					func() resource.ID { return to.ResourceID() },
				),
			)

			It(
				"Should move the schematic with update on it and both projects",
				func(ctx SpecContext) {
					u := newUser(ctx, grant(update, append(
						groupIDs(),
						from.ResourceID(),
						to.ResourceID(),
						sc.ResourceID(),
					)...))
					MustSucceed(move(ctx, u))
					var stored schematic.Schematic
					Expect(svc.Schematic.NewRetrieve().
						Where(schematic.MatchKeys(sc.Key)).
						Entry(&stored).
						Exec(ctx, db)).To(Succeed())
					Expect(stored.Project).To(Equal(&to.Key))
				},
			)
		})
	})

	Describe("Retrieve", func() {
		var top, nested, devices group.Group
		BeforeEach(func(ctx SpecContext) {
			top = newGroup(ctx, resource.TypeChannel, nil)
			nested = newGroup(ctx, resource.TypeChannel, &top)
			devices = newGroup(ctx, resource.TypeDevice, nil)
		})
		retrieve := func(
			ctx SpecContext,
			req apigroup.RetrieveRequest,
		) apigroup.RetrieveResponse {
			GinkgoHelper()
			u := newUser(ctx, grant([]access.Action{access.ActionRetrieve}, groups))
			return MustSucceed(retrieveGroups(AuthedCtx(ctx, u), req))
		}
		all := func() []group.Key { return []group.Key{top.Key, nested.Key, devices.Key} }

		It(
			"Should keep only the groups under the given parents",
			func(ctx SpecContext) {
				res := retrieve(ctx, apigroup.RetrieveRequest{
					Where: &group.Where{Parents: []resource.ID{top.ResourceID()}},
				})
				Expect(keys(res.Groups)).To(Equal([]group.Key{nested.Key}))
			},
		)

		It("Should keep only the groups with no parent", func(ctx SpecContext) {
			res := retrieve(ctx, apigroup.RetrieveRequest{
				Where: &group.Where{
					Key:    &filter.Set[group.Key]{In: all()},
					Nested: new(false),
				},
			})
			Expect(keys(res.Groups)).To(ConsistOf(top.Key, devices.Key))
		})

		It("Should keep only the groups of the given scopes", func(ctx SpecContext) {
			res := retrieve(ctx, apigroup.RetrieveRequest{
				Where: &group.Where{
					Key:   &filter.Set[group.Key]{In: all()},
					Scope: &filter.Set[resource.Type]{Eq: new(resource.TypeDevice)},
				},
			})
			Expect(keys(res.Groups)).To(Equal([]group.Key{devices.Key}))
		})

		It(
			"Should reject the request when retrieve is not granted on a match",
			func(ctx SpecContext) {
				u := newUser(ctx)
				Expect(retrieveGroups(AuthedCtx(ctx, u), apigroup.RetrieveRequest{
					Where: &group.Where{Key: &filter.Set[group.Key]{Eq: &top.Key}},
				})).Error().To(MatchError(access.ErrDenied))
			},
		)
	})

	Describe("Retrieve ancestors_of", func() {
		It("Should return the groups above the given groups", func(ctx SpecContext) {
			top := newGroup(ctx, resource.TypeChannel, nil)
			mid := newGroup(ctx, resource.TypeChannel, &top)
			leaf := newGroup(ctx, resource.TypeChannel, &mid)
			u := newUser(ctx, grant([]access.Action{access.ActionRetrieve}, groups))
			res := MustSucceed(retrieveGroups(
				AuthedCtx(ctx, u),
				ancestorsOf(leaf.Key),
			))
			Expect(keys(res.Groups)).To(ConsistOf(top.Key, mid.Key))
		})

		It(
			"Should reject the request when retrieve is not granted on a named group",
			func(ctx SpecContext) {
				top := newGroup(ctx, resource.TypeChannel, nil)
				leaf := newGroup(ctx, resource.TypeChannel, &top)
				Expect(retrieveGroups(
					AuthedCtx(ctx, newUser(ctx)),
					ancestorsOf(leaf.Key),
				)).Error().To(MatchError(access.ErrDenied))
			},
		)

		DescribeTable(
			"Should reject ancestors_of below the top level of Where when retrieve "+
				"is not granted on the named group",
			func(ctx SpecContext, wrap func(group.Where) group.Where) {
				top := newGroup(ctx, resource.TypeChannel, nil)
				leaf := newGroup(ctx, resource.TypeChannel, &top)
				u := newUser(ctx, grant(
					[]access.Action{access.ActionRetrieve},
					top.ResourceID(),
				))
				where := wrap(group.Where{AncestorsOf: []group.Key{leaf.Key}})
				Expect(retrieveGroups(
					AuthedCtx(ctx, u),
					apigroup.RetrieveRequest{Where: &where},
				)).Error().To(MatchError(access.ErrDenied))
			},
			Entry("and", func(w group.Where) group.Where {
				return group.Where{And: []group.Where{w}}
			}),
			Entry("or", func(w group.Where) group.Where {
				return group.Where{Or: []group.Where{w}}
			}),
			Entry("not", func(w group.Where) group.Where {
				return group.Where{Not: &w}
			}),
		)

		It(
			"Should leave out the ancestors that the subject cannot retrieve",
			func(ctx SpecContext) {
				top := newGroup(ctx, resource.TypeChannel, nil)
				mid := newGroup(ctx, resource.TypeChannel, &top)
				leaf := newGroup(ctx, resource.TypeChannel, &mid)
				u := newUser(ctx, grant(
					[]access.Action{access.ActionRetrieve},
					leaf.ResourceID(),
					mid.ResourceID(),
				))
				res := MustSucceed(retrieveGroups(
					AuthedCtx(ctx, u),
					ancestorsOf(leaf.Key),
				))
				Expect(keys(res.Groups)).To(Equal([]group.Key{mid.Key}))
			},
		)
	})
})
