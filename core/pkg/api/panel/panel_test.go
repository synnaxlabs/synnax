// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apipanel "github.com/synnaxlabs/synnax/pkg/api/panel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createPanel persists a panel in the suite project and returns it with its key
// populated. The write commits at once so the api enforcer can observe the new panel.
func createPanel(ctx context.Context, name string) panel.Panel {
	GinkgoHelper()
	p := panel.Panel{Name: name, Project: &proj.Key}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return panelSvc.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return p
}

var _ = Describe("Service", func() {
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var (
				u   user.User
				key string
			)
			BeforeEach(func(ctx SpecContext) {
				u = newUser(ctx)
				panels := resource.ID{Type: resource.TypePanel}
				grant(ctx, u.ResourceID(), access.ActionCreate, panels)
				grant(ctx, u.ResourceID(), access.ActionRetrieve, panels)
				grant(ctx, u.ResourceID(), access.ActionUpdate, proj.ResourceID())
				key = uuid.New().String()
			})
			send := func(ctx context.Context, name string) (apipanel.CreateResponse, error) {
				return create(KeyedCtx(AuthedCtx(ctx, u), key), apipanel.CreateRequest{
					Panels: []panel.Panel{{Name: name, Project: &proj.Key}},
				})
			}

			It("Should return the same panel for a retry", func(ctx SpecContext) {
				first := MustSucceed(send(ctx, key))
				second := MustSucceed(send(ctx, key))
				Expect(second.Panels).To(HaveLen(1))
				Expect(second.Panels[0].Key).To(Equal(first.Panels[0].Key))
			})

			It("Should replay a draft for a user with no create on panels", func(
				ctx SpecContext,
			) {
				u = newUser(ctx)
				grant(ctx, u.ResourceID(), access.ActionRetrieve, proj.ResourceID())
				grant(ctx, u.ResourceID(), access.ActionRetrieve, u.ResourceID())
				draft := panel.Panel{
					Key:     uuid.New(),
					Name:    "draft",
					Project: &proj.Key,
					Owner:   &u.Key,
				}
				req := func() apipanel.CreateRequest {
					return apipanel.CreateRequest{Panels: []panel.Panel{draft}}
				}
				keyed := KeyedCtx(AuthedCtx(ctx, u), key)
				MustSucceed(create(keyed, req()))
				second := MustSucceed(create(keyed, req()))
				Expect(second.Panels).To(HaveLen(1))
				Expect(second.Panels[0].Key).To(Equal(draft.Key))
			})

			It("Should send no broadcast for a retry", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				rec := &Recorder[panel.Key, panel.Action]{}
				DeferCleanup(panelSvc.OnAction(rec.Record))
				MustSucceed(send(ctx, key))
				Expect(rec.Snapshot()).To(BeEmpty())
			})

			It("Should return a not found error for a deleted panel", func(
				ctx SpecContext,
			) {
				first := MustSucceed(send(ctx, key))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return panelSvc.NewWriter(tx).Delete(ctx, first.Panels[0].Key)
				})).To(Succeed())
				Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should deny a retry without retrieve on the panel", func(
				ctx SpecContext,
			) {
				u = newUser(ctx)
				grantCreate(ctx, u.ResourceID())
				first := MustSucceed(send(ctx, key))
				Expect(send(ctx, key)).Error().To(
					Denied(
						u,
						access.ActionRetrieve,
						panel.ResourceID(first.Panels[0].Key),
					),
				)
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				Expect(
					send(ctx, "other"),
				).Error().
					To(MatchError(idempotency.ErrMismatch))
			})
		})

		It(
			"Should reject the request when the subject has no create policy",
			func(ctx SpecContext) {
				u := newUser(ctx)
				p := panel.Panel{Key: uuid.New(), Name: "no-policy", Project: &proj.Key}
				Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
					Panels: []panel.Panel{p},
				})).Error().To(MatchError(access.ErrDenied))
			},
		)

		It("Should refuse the create without create on the panel", func(
			ctx SpecContext,
		) {
			u := newUser(ctx)
			grant(ctx, u.ResourceID(), access.ActionUpdate, proj.ResourceID())
			p := panel.Panel{Key: uuid.New(), Name: "denied", Project: &proj.Key}
			Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels: []panel.Panel{p},
			})).Error().To(Denied(u, access.ActionCreate, p.ResourceID()))
			Expect(panelSvc.NewRetrieve().
				Where(panel.MatchKeys(p.Key)).
				Entry(&panel.Panel{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a panel whose key exists", func(ctx SpecContext) {
			u := newUser(ctx)
			grantCreate(ctx, u.ResourceID())
			stored := createPanel(ctx, "stored")
			Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels: []panel.Panel{
					{Key: stored.Key, Name: "overwritten", Project: &proj.Key},
				},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("panel %s already exists", stored.Key)),
			))
			Expect(retrievePanel(ctx, stored.Key).Name).To(Equal("stored"))
		})

		It("Should create the panels in the provided project", func(ctx SpecContext) {
			u := newUser(ctx)
			p := panel.Panel{Key: uuid.New(), Name: "with-parent", Project: &proj.Key}
			grantCreate(ctx, u.ResourceID())
			res := MustSucceed(
				create(AuthedCtx(ctx, u), apipanel.CreateRequest{
					Panels: []panel.Panel{p},
				}),
			)
			Expect(res.Panels).To(HaveLen(1))
			Expect(res.Panels[0].Key).To(Equal(p.Key))
			var got panel.Panel
			Expect(panelSvc.NewRetrieve().Where(panel.MatchKeys(p.Key)).
				Entry(&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Name).To(Equal("with-parent"))
			Expect(got.Project).To(HaveValue(Equal(proj.Key)))
		})

		It("Should create and delete a draft without update on its owner", func(
			ctx SpecContext,
		) {
			u := newUser(ctx)
			grantCreate(ctx, u.ResourceID())
			grant(ctx, u.ResourceID(), access.ActionRetrieve, u.ResourceID())
			grant(ctx, u.ResourceID(), access.ActionRetrieve, proj.ResourceID())
			p := panel.Panel{
				Key:     uuid.New(),
				Name:    "draft",
				Project: &proj.Key,
				Owner:   &u.Key,
			}
			MustSucceed(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels: []panel.Panel{p},
			}))
			Expect(retrievePanel(ctx, p.Key).Owner).To(HaveValue(Equal(u.Key)))
			grant(ctx, u.ResourceID(), access.ActionDelete, p.ResourceID())
			MustSucceed(del(AuthedCtx(ctx, u), apipanel.DeleteRequest{
				Keys: []panel.Key{p.Key},
			}))
			Expect(panelSvc.NewRetrieve().
				Where(panel.MatchKeys(p.Key)).
				Entry(&panel.Panel{}).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			u := newUser(ctx)
			grantCreate(ctx, u.ResourceID())
			rec := &Recorder[panel.Key, panel.Action]{}
			DeferCleanup(panelSvc.OnAction(rec.Record))
			p := panel.Panel{Key: uuid.New(), Name: "broadcast", Project: &proj.Key}
			MustSucceed(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels:      []panel.Panel{p},
				DispatchKey: "dk-create",
			}))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].Key).To(Equal(p.Key))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		})

		It(
			"Should reject the request without update on the owner",
			func(ctx SpecContext) {
				u := newUser(ctx)
				grant(ctx, u.ResourceID(), access.ActionCreate,
					resource.ID{Type: resource.TypePanel})
				p := panel.Panel{Key: uuid.New(), Name: "denied", Project: &proj.Key}
				Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
					Panels: []panel.Panel{p},
				})).Error().To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should reject a panel with no project",
			func(ctx SpecContext) {
				u := newUser(ctx)
				p := panel.Panel{Key: uuid.New(), Name: "no-owner"}
				grant(ctx, u.ResourceID(), access.ActionCreate,
					resource.ID{Type: resource.TypePanel})
				Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
					Panels: []panel.Panel{p},
				})).Error().To(MatchError(ContainSubstring(
					"must belong to a project",
				)))
			},
		)

		It(
			"Should reject the request when the subject cannot create in the project",
			func(ctx SpecContext) {
				u := newUser(ctx)
				p := panel.Panel{Key: uuid.New(), Name: "denied", Project: &proj.Key}
				grant(ctx, u.ResourceID(), access.ActionCreate,
					resource.ID{Type: resource.TypePanel})
				Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
					Panels: []panel.Panel{p},
				})).Error().To(MatchError(access.ErrDenied))
			},
		)
	})

	Describe("Retrieve", func() {
		It("Should leave out the panels that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			u := newUser(ctx)
			granted := createPanel(ctx, "leave-out-granted")
			createPanel(ctx, "leave-out-denied")
			grant(ctx, u.ResourceID(), access.ActionRetrieve, granted.ResourceID())
			res := MustSucceed(retrieve(AuthedCtx(ctx, u), apipanel.RetrieveRequest{}))
			Expect(res.Panels).To(HaveExactElements(HaveField("Key", granted.Key)))
		})

		It(
			"Should return the panels matching the requested keys",
			func(ctx SpecContext) {
				p := createPanel(ctx, "retrievable")
				grant(ctx, author.ResourceID(), access.ActionRetrieve, p.ResourceID())
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
						Where: &panel.Where{
							Key: &filter.Set[panel.Key]{In: []panel.Key{p.Key}},
						},
					}),
				)
				Expect(res.Panels).To(HaveLen(1))
				Expect(res.Panels[0].Key).To(Equal(p.Key))
				Expect(res.Panels[0].Name).To(Equal("retrievable"))
			},
		)

		It(
			"Should reject the request when the subject cannot retrieve a matched panel",
			func(ctx SpecContext) {
				p := createPanel(ctx, "forbidden")
				Expect(retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
					Where: &panel.Where{
						Key: &filter.Set[panel.Key]{In: []panel.Key{p.Key}},
					},
				})).Error().To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should omit missing keys from a multi-key retrieve instead of failing",
			func(ctx SpecContext) {
				p := createPanel(ctx, "partial-survivor")
				missing := uuid.New()
				grant(ctx, author.ResourceID(), access.ActionRetrieve,
					panel.ResourceID(p.Key), panel.ResourceID(missing))
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
						Where: &panel.Where{
							Key: &filter.Set[panel.Key]{
								In: []panel.Key{p.Key, missing},
							},
						},
					}),
				)
				Expect(res.Panels).To(HaveLen(1))
				Expect(res.Panels[0].Key).To(Equal(p.Key))
			},
		)

		It(
			"Should return an empty result when every requested key is missing",
			func(ctx SpecContext) {
				missing := uuid.New()
				grant(ctx, author.ResourceID(), access.ActionRetrieve,
					panel.ResourceID(missing))
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
						Where: &panel.Where{
							Key: &filter.Set[panel.Key]{In: []panel.Key{missing}},
						},
					}),
				)
				Expect(res.Panels).To(BeEmpty())
			},
		)

		It("Should return the panels of the requested projects", func(ctx SpecContext) {
			p := createPanel(ctx, "in-project")
			grant(ctx, author.ResourceID(), access.ActionRetrieve, p.ResourceID())
			res := MustSucceed(
				retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
					Where: &panel.Where{
						Key:      &filter.Set[panel.Key]{Eq: &p.Key},
						Projects: []project.Key{proj.Key},
					},
				}),
			)
			Expect(res.Panels).To(HaveLen(1))
			res = MustSucceed(
				retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
					Where: &panel.Where{
						Key:      &filter.Set[panel.Key]{Eq: &p.Key},
						Projects: []project.Key{uuid.New()},
					},
				}),
			)
			Expect(res.Panels).To(BeEmpty())
		})

		It("Should honor the limit", func(ctx SpecContext) {
			a := createPanel(ctx, "page-a")
			b := createPanel(ctx, "page-b")
			grant(ctx, author.ResourceID(), access.ActionRetrieve,
				a.ResourceID(), b.ResourceID())
			res := MustSucceed(
				retrieve(AuthedCtx(ctx, author), apipanel.RetrieveRequest{
					Where: &panel.Where{
						Key: &filter.Set[panel.Key]{In: []panel.Key{a.Key, b.Key}},
					},
					Limit: new(uint32(1)),
				}),
			)
			Expect(res.Panels).To(HaveLen(1))
		})
	})

	Describe("Dispatch", func() {
		It(
			"Should reject the request when the subject has no update policy",
			func(ctx SpecContext) {
				p := createPanel(ctx, "dispatch-denied")
				Expect(
					dispatch(
						AuthedCtx(ctx, author),
						apipanel.DispatchRequest{
							Key:         p.Key,
							DispatchKey: "sess-1",
							Actions: []panel.Action{
								panel.NewSetAction(
									panel.SetPayload{
										Path:  []string{"name"},
										Value: "x",
									},
								),
							},
						},
					),
				).Error().
					To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should apply the action sequence to the target panel",
			func(ctx SpecContext) {
				p := createPanel(ctx, "dispatch-ok")
				grant(ctx, author.ResourceID(), access.ActionUpdate, p.ResourceID())
				Expect(
					dispatch(
						AuthedCtx(ctx, author),
						apipanel.DispatchRequest{
							Key:         p.Key,
							DispatchKey: "sess-1",
							Actions: []panel.Action{
								panel.NewSetAction(
									panel.SetPayload{
										Path:  []string{"name"},
										Value: "renamed",
									},
								),
							},
						},
					),
				).Error().
					To(Succeed())
				var got panel.Panel
				Expect(panelSvc.NewRetrieve().Where(panel.MatchKeys(p.Key)).
					Entry(&got).Exec(ctx, db)).To(Succeed())
				Expect(got.Name).To(Equal("renamed"))
			},
		)
	})

	Describe("Delete", func() {
		var (
			u user.User
			p panel.Panel
		)
		BeforeEach(func(ctx SpecContext) {
			u = newUser(ctx)
			p = createPanel(ctx, "Deleted")
		})
		deleteAs := func(ctx SpecContext) (struct{}, error) {
			return del(AuthedCtx(ctx, u), apipanel.DeleteRequest{
				Keys: []panel.Key{p.Key},
			})
		}
		panelID := func() resource.ID { return p.ResourceID() }
		projectID := func() resource.ID { return proj.ResourceID() }
		DescribeTable(
			"Should refuse the delete and keep the panel",
			func(
				ctx SpecContext,
				granted access.Action,
				grantedOn func() resource.ID,
				refused access.Action,
				refusedOn func() resource.ID,
			) {
				grant(ctx, u.ResourceID(), granted, grantedOn())
				Expect(deleteAs(ctx)).Error().To(Denied(u, refused, refusedOn()))
				Expect(retrievePanel(ctx, p.Key).Key).To(Equal(p.Key))
			},
			Entry(
				"without delete on the panel",
				access.ActionUpdate,
				projectID,
				access.ActionDelete,
				panelID,
			),
			Entry(
				"without update on its project",
				access.ActionDelete,
				panelID,
				access.ActionUpdate,
				projectID,
			),
		)
		It(
			"Should delete the panel with delete on it and update on its project",
			func(ctx SpecContext) {
				grant(ctx, u.ResourceID(), access.ActionDelete, panelID())
				grant(ctx, u.ResourceID(), access.ActionUpdate, projectID())
				MustSucceed(deleteAs(ctx))
				Expect(panelSvc.NewRetrieve().
					Where(panel.MatchKeys(p.Key)).
					Entry(&panel.Panel{}).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)
	})
})

// createGroup creates a group in the suite project.
func createGroup(ctx SpecContext, name string) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Parent: new(project.ResourceID(proj.Key))}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g
}

func retrievePanel(ctx SpecContext, key panel.Key) panel.Panel {
	GinkgoHelper()
	var p panel.Panel
	Expect(panelSvc.NewRetrieve().
		Where(panel.MatchKeys(key)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return p
}

var _ = Describe("Create in a group", func() {
	newPanel := func(name string, g group.Group) panel.Panel {
		return panel.Panel{
			Key:     uuid.New(),
			Name:    name,
			Project: &proj.Key,
			Group:   &g.Key,
		}
	}
	It(
		"Should refuse the create without update on the group",
		func(ctx SpecContext) {
			u := newUser(ctx)
			g := createGroup(ctx, "Create denied")
			grantCreate(ctx, u.ResourceID())
			Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels: []panel.Panel{newPanel("Denied", g)},
			})).Error().To(MatchError(access.ErrDenied))
		},
	)
	It("Should create the panel with update on the group", func(ctx SpecContext) {
		u := newUser(ctx)
		g := createGroup(ctx, "Create granted")
		grantCreate(ctx, u.ResourceID())
		grant(ctx, u.ResourceID(), access.ActionUpdate, g.ResourceID())
		p := newPanel("Granted", g)
		Expect(create(AuthedCtx(ctx, u), apipanel.CreateRequest{
			Panels: []panel.Panel{p},
		})).Error().ToNot(HaveOccurred())
		Expect(retrievePanel(ctx, p.Key).Group).To(Equal(&g.Key))
	})
	Context("Under another project", func() {
		var (
			u    user.User
			dest project.Project
			g    group.Group
		)
		BeforeEach(func(ctx SpecContext) {
			u = newUser(ctx)
			grantCreate(ctx, u.ResourceID())
			dest = project.Project{Name: "Create destination"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projectSvc.NewWriter(tx).Create(ctx, &dest)
			})).To(Succeed())
			g = group.Group{Name: "Create destination", Parent: new(dest.ResourceID())}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
		})
		createIn := func(
			ctx SpecContext,
			carried *project.Key,
		) (apipanel.CreateResponse, error) {
			return create(AuthedCtx(ctx, u), apipanel.CreateRequest{
				Panels: []panel.Panel{
					{
						Key:     uuid.New(),
						Project: carried,
						Name:    "Elsewhere",
						Group:   &g.Key,
					},
				},
			})
		}
		DescribeTable(
			"Should refuse a create in a group without update on the group's project",
			func(ctx SpecContext, carried func() *project.Key) {
				grant(ctx, u.ResourceID(), access.ActionUpdate, g.ResourceID())
				Expect(
					createIn(ctx, carried()),
				).Error().
					To(MatchError(access.ErrDenied))
			},
			Entry(
				"with the project it carries",
				func() *project.Key { return &proj.Key },
			),
			Entry("with no project", func() *project.Key { return nil }),
		)
		It(
			"Should create the panel with update on the group's project",
			func(ctx SpecContext) {
				grant(
					ctx,
					u.ResourceID(),
					access.ActionUpdate,
					g.ResourceID(),
					dest.ResourceID(),
				)
				res := MustSucceed(createIn(ctx, nil))
				Expect(
					retrievePanel(ctx, res.Panels[0].Key).Project,
				).To(Equal(&dest.Key))
			},
		)
	})
})

var _ = Describe("Dispatch of a move", func() {
	var (
		u      user.User
		target panel.Panel
		g      group.Group
		dest   project.Project
		destG  group.Group
		rec    *Recorder[panel.Key, panel.Action]
	)
	BeforeEach(func(ctx SpecContext) {
		u = newUser(ctx)
		target = createPanel(ctx, "Moved")
		g = createGroup(ctx, "Source")
		dest = project.Project{Name: "Destination"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &dest)
		})).To(Succeed())
		destG = group.Group{Name: "Destination", Parent: new(dest.ResourceID())}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &destG)
		})).To(Succeed())
		rec = &Recorder[panel.Key, panel.Action]{}
	})
	setGroup := func(k group.Key) panel.Action {
		return panel.NewSetAction(panel.SetPayload{Path: []string{"group"}, Value: k})
	}
	setProject := func(k project.Key) panel.Action {
		return panel.NewSetAction(panel.SetPayload{Path: []string{"project"}, Value: k})
	}
	removeGroup := panel.NewRemoveAction(panel.RemovePayload{Key: "group"})
	// inGroup moves the panel into g.
	inGroup := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := panelSvc.NewWriter(tx).Apply(ctx, target.Key, setGroup(g.Key))
			return err
		})).To(Succeed())
	}
	// moveAs grants u update on the panel and on objects, records the broadcasts that
	// follow, and dispatches acts as u.
	moveAs := func(
		ctx SpecContext,
		acts []panel.Action,
		objects ...resource.ID,
	) (apipanel.DispatchResponse, error) {
		GinkgoHelper()
		grant(
			ctx,
			u.ResourceID(),
			access.ActionUpdate,
			append(objects, target.ResourceID())...,
		)
		DeferCleanup(panelSvc.OnAction(rec.Record))
		return dispatch(AuthedCtx(ctx, u), apipanel.DispatchRequest{
			Key:         target.Key,
			DispatchKey: "dk-move",
			Actions:     acts,
		})
	}
	It("Should move the panel into a group", func(ctx SpecContext) {
		Expect(moveAs(ctx, []panel.Action{setGroup(g.Key)}, g.ResourceID())).
			To(HaveField("Actions", BeEmpty()))
		Expect(retrievePanel(ctx, target.Key).Group).To(Equal(&g.Key))
		Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
			HaveField("DispatchKey", "dk-move"),
			HaveField("Actions", []panel.Action{setGroup(g.Key)}),
		)))
	})
	It(
		"Should move the panel into the project of a group in another project",
		func(ctx SpecContext) {
			res := MustSucceed(moveAs(
				ctx,
				[]panel.Action{setGroup(destG.Key)},
				destG.ResourceID(),
				project.ResourceID(proj.Key),
				dest.ResourceID(),
			))
			Expect(res.Actions).To(Equal([]panel.Action{setProject(dest.Key)}))
			moved := retrievePanel(ctx, target.Key)
			Expect(moved.Group).To(Equal(&destG.Key))
			Expect(moved.Project).To(Equal(&dest.Key))
			Expect(rec.Snapshot()).To(HaveExactElements(HaveField(
				"Actions",
				[]panel.Action{setGroup(destG.Key), setProject(dest.Key)},
			)))
		},
	)
	It("Should move the panel out of its group", func(ctx SpecContext) {
		inGroup(ctx)
		Expect(moveAs(ctx, []panel.Action{removeGroup}, g.ResourceID())).
			To(HaveField("Actions", BeEmpty()))
		Expect(retrievePanel(ctx, target.Key).Group).To(BeNil())
	})
	It("Should move the panel into another project", func(ctx SpecContext) {
		Expect(moveAs(
			ctx,
			[]panel.Action{setProject(dest.Key)},
			project.ResourceID(proj.Key),
			dest.ResourceID(),
		)).To(HaveField("Actions", BeEmpty()))
		Expect(retrievePanel(ctx, target.Key).Project).To(Equal(&dest.Key))
	})
	It(
		"Should move the panel out of its group when it moves into another project",
		func(ctx SpecContext) {
			inGroup(ctx)
			res := MustSucceed(moveAs(
				ctx,
				[]panel.Action{setProject(dest.Key)},
				g.ResourceID(),
				project.ResourceID(proj.Key),
				dest.ResourceID(),
			))
			Expect(res.Actions).To(Equal([]panel.Action{removeGroup}))
			moved := retrievePanel(ctx, target.Key)
			Expect(moved.Group).To(BeNil())
			Expect(moved.Project).To(Equal(&dest.Key))
		},
	)
	It("Should refuse a move into a group that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(moveAs(ctx, []panel.Action{setGroup(missing)})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", missing)),
		))
		Expect(retrievePanel(ctx, target.Key).Group).To(BeNil())
		Expect(rec.Snapshot()).To(BeEmpty())
	})
	DescribeTable(
		"Should refuse a move without update on a record it changes",
		func(
			ctx SpecContext,
			grouped bool,
			move func() ([]panel.Action, []resource.ID, resource.ID),
		) {
			if grouped {
				inGroup(ctx)
			}
			before := retrievePanel(ctx, target.Key)
			acts, granted, refused := move()
			Expect(moveAs(ctx, acts, granted...)).Error().
				To(Denied(u, access.ActionUpdate, refused))
			Expect(retrievePanel(ctx, target.Key)).To(Equal(before))
			Expect(rec.Snapshot()).To(BeEmpty())
		},
		Entry(
			"into a group without the group",
			false,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setGroup(g.Key)}, nil, g.ResourceID()
			},
		),
		Entry(
			"into a group of another project without that project",
			false,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setGroup(destG.Key)},
					[]resource.ID{destG.ResourceID(), project.ResourceID(proj.Key)},
					dest.ResourceID()
			},
		),
		Entry(
			"into a group of another project without the source project",
			false,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setGroup(destG.Key)},
					[]resource.ID{destG.ResourceID(), dest.ResourceID()},
					project.ResourceID(proj.Key)
			},
		),
		Entry(
			"into another project without that project",
			false,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setProject(dest.Key)},
					[]resource.ID{project.ResourceID(proj.Key)},
					dest.ResourceID()
			},
		),
		Entry(
			"into another project without the source project",
			false,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setProject(dest.Key)},
					[]resource.ID{dest.ResourceID()},
					project.ResourceID(proj.Key)
			},
		),
		Entry(
			"out of a group without the group",
			true,
			func() ([]panel.Action, []resource.ID, resource.ID) {
				return []panel.Action{setProject(dest.Key)},
					[]resource.ID{project.ResourceID(proj.Key), dest.ResourceID()},
					g.ResourceID()
			},
		),
	)
})

var _ = Describe("OwnedTables and OwnedPlaces", func() {
	It("Should name the table of a draft and the table of its project", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		tx := DeferClose(db.OpenTx())
		p := panel.Panel{
			Key:     uuid.New(),
			Name:    "draft",
			Project: &proj.Key,
			Owner:   &u.Key,
		}
		Expect(panelSvc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		changes := gorp.ChangesOf(tx)
		tables := make([]string, 0, len(changes))
		var places []string
		for _, c := range changes {
			tables = append(tables, c.Record.Table)
			for _, l := range c.Added {
				if l.Kind == gorp.Place {
					places = append(places, l.Target.Table)
				}
			}
		}
		Expect(tables).To(ConsistOf(apipanel.OwnedTables()))
		Expect(places).To(ConsistOf(apipanel.OwnedPlaces()))
	})
})
