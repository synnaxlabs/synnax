// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat    *status.Service
		rackSvc *rack.Service
		svc     *controller.Service
		tx      gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		stat = env.Status
		rackSvc = env.Rack
		svc = MustOpen(controller.OpenService(ctx, controller.ServiceConfig{
			DB:     db,
			Status: stat,
			Rack:   rackSvc,
		}))

		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		Expect(enableLogix(ctx, tx, rackSvc)).To(Succeed())
	})

	create := func(ctx context.Context) controller.Controller {
		GinkgoHelper()
		c := newController(rackSvc.EmbeddedKey)
		Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		return c
	}
	createRack := func(ctx context.Context, integrations ...rack.Integration) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Other", Integrations: integrations}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}
	retrieve := func(ctx context.Context, key controller.Key) controller.Controller {
		GinkgoHelper()
		var c controller.Controller
		Expect(svc.NewRetrieve().
			Where(controller.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, tx)).To(Succeed())
		return c
	}
	retrieveStatus := func(ctx context.Context, key controller.Key) controller.Status {
		GinkgoHelper()
		var c controller.Status
		Expect(stat.NewRetrieve[controller.StatusDetails]().
			Where(status.MatchOwners[controller.StatusDetails](controller.ResourceID(key))).
			Entry(&c).
			Exec(ctx, tx)).To(Succeed())
		return c
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[controller.Key, *controller.Controller] {
		return svctestutil.Handles[controller.Key, *controller.Controller]{
			Tx: tx,
			New: func(name string, h handle.Handle) *controller.Controller {
				r := newController(rackSvc.EmbeddedKey)
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *controller.Controller) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *controller.Controller, rename bool) error {
				return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, r)
			},
			Set: func(
				ctx context.Context,
				key controller.Key,
				field string,
				value any,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, controller.NewSetAction(
					controller.SetPayload{Path: []string{field}, Value: value},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*controller.Controller, error) {
				match, err := controller.MatchWhere(controller.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []controller.Controller
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*controller.ServiceConfig)) {
				cfg := controller.ServiceConfig{DB: db, Status: stat, Rack: rackSvc}
				unset(&cfg)
				Expect(controller.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *controller.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *controller.ServiceConfig) {
				c.Status = nil
			}),
			Entry("rack", "rack", func(c *controller.ServiceConfig) { c.Rack = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := controller.ServiceConfig{DB: db}.Override(controller.ServiceConfig{
				Status: stat,
				Rack:   rackSvc,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Rack).To(BeIdenticalTo(rackSvc))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[controller.Key]{
				Keys: []controller.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the controller, and write a pending status", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			Expect(c.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, c.Key)).To(Equal(c))
			st := retrieveStatus(ctx, c.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal(c.Name))
			Expect(st.Details.Controller).To(Equal(c.Key))
			Expect(st.Details.Rack).To(Equal(c.Rack))
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			c := newController(rackSvc.EmbeddedKey)
			c.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			Expect(retrieve(ctx, c.Key).Key).To(Equal(c.Key))
		})

		It("Should refuse a key that another controller holds", func(ctx SpecContext) {
			c := create(ctx)
			again := newController(rackSvc.EmbeddedKey)
			again.Key = c.Key
			again.Name = "Other"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, c.Key).Name).To(Equal(c.Name))
		})

		It("Should reject a rack that does not run Logix", func(ctx SpecContext) {
			c := newController(createRack(ctx, rack.IntegrationModbus))
			Expect(svc.NewWriter(tx).Create(ctx, &c)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not run the logix integration")),
			))
		})

		DescribeTable("Should reject an invalid controller",
			func(ctx SpecContext, change func(*controller.Controller)) {
				c := newController(rackSvc.EmbeddedKey)
				change(&c)
				Expect(svc.NewWriter(tx).Create(ctx, &c)).
					To(MatchError(validate.ErrValidation))
			},
			Entry("no name", func(c *controller.Controller) { c.Name = "" }),
			Entry("a missing rack", func(c *controller.Controller) { c.Rack = 999 }),
			Entry("no host", func(c *controller.Controller) { c.Address.Host = "" }),
			Entry("a host with a path", func(c *controller.Controller) {
				c.Address.Host = "plc/1"
			}),
			Entry("no path", func(c *controller.Controller) { c.Path = "" }),
			Entry("a path of one number", func(c *controller.Controller) {
				c.Path = "1"
			}),
		)

		DescribeTable("Should accept a host",
			func(ctx SpecContext, host string) {
				c := newController(rackSvc.EmbeddedKey)
				c.Address.Host = host
				Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			},
			Entry("hostname", "plc-1.plant.local"),
			Entry("IPv4", "10.0.0.5"),
		)
	})

	Describe("Apply", func() {
		set := func(path []string, value any) controller.Action {
			return controller.NewSetAction(
				controller.SetPayload{Path: path, Value: value},
			)
		}

		It("Should rename the controller and its status", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set([]string{"name"}, "Mixer"))).
				To(Succeed())
			Expect(retrieve(ctx, c.Key).Name).To(Equal("Mixer"))
			Expect(retrieveStatus(ctx, c.Key).Name).To(Equal("Mixer"))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			c := create(ctx)
			other := createRack(ctx, rack.IntegrationLogix)
			move := set([]string{"rack"}, other)
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, move)).To(Succeed())
			Expect(retrieveStatus(ctx, c.Key).Details.Rack).To(Equal(other))
		})

		It("Should reject a move to a rack that does not run Logix", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			move := set([]string{"rack"}, createRack(ctx))
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, move)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not run the logix integration")),
			))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			Expect(stat.NewWriter(tx).Delete(ctx, retrieveStatus(ctx, c.Key).Key)).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, c.Key, set([]string{"name"}, "Mixer"))).
				To(Succeed())
			st := retrieveStatus(ctx, c.Key)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal("Mixer"))
		})

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			c := create(ctx)
			w := svc.NewWriter(tx)
			Expect(w.Apply(ctx, c.Key, set([]string{"name"}, "Mixer"))).To(Succeed())
			Expect(w.Apply(
				ctx,
				c.Key,
				set([]string{"path"}, "1,3"),
			)).To(Succeed())
			got := retrieve(ctx, c.Key)
			Expect(got.Name).To(Equal("Mixer"))
			Expect(got.Path).To(Equal("1,3"))
			Expect(got.Address).To(Equal(c.Address))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should apply none of the actions when one fails", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				c.Key,
				set([]string{"name"}, "Mixer"),
				set([]string{"name"}, ""),
			)).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, c.Key)).To(Equal(c))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				c.Key,
				controller.NewCreateAction(controller.CreatePayload{Controller: c}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing controller", func(ctx SpecContext) {
			rename := set([]string{"name"}, "Mixer")
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), rename)).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should remove the controller and its status", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, c.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(controller.MatchKeys(c.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st controller.Status
			Expect(stat.NewRetrieve[controller.StatusDetails]().
				Where(status.MatchOwners[controller.StatusDetails](controller.ResourceID(c.Key))).
				Entry(&st).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Hash", func() {
		hash := func(ctx context.Context, key *controller.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key controller.Key, path []string, value any) {
			GinkgoHelper()
			a := controller.NewSetAction(
				controller.SetPayload{Path: path, Value: value},
			)
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the controller table", func() {
			Expect(controller.HashedTables()).To(ConsistOf("logix_controller"))
		})

		DescribeTable(
			"Should change with an edit to the address or the path",
			func(ctx SpecContext, path []string, value any) {
				c := create(ctx)
				before := hash(ctx, &c.Key)
				apply(ctx, c.Key, path, value)
				Expect(hash(ctx, &c.Key)).ToNot(Equal(before))
			},
			Entry("host", []string{"address", "host"}, "10.0.0.6"),
			Entry("port", []string{"address", "port"}, 44819),
			Entry("path", []string{"path"}, "1,3"),
		)

		DescribeTable("Should not change with an edit to",
			func(ctx SpecContext, field string) {
				c := create(ctx)
				before := hash(ctx, &c.Key)
				apply(ctx, c.Key, []string{field}, "renamed")
				Expect(hash(ctx, &c.Key)).To(Equal(before))
			},
			Entry("the name", "name"),
			Entry("the handle", "handle"),
		)

		It(
			"Should not change when the controller moves to a group",
			func(ctx SpecContext) {
				c := create(ctx)
				before := hash(ctx, &c.Key)
				g := group.Group{
					Key:    uuid.New(),
					Name:   "Pumps",
					Parent: new(c.Rack.ResourceID()),
					Scope:  resource.TypeDevice,
				}
				Expect(gorp.NewCreate[group.Key, *group.Group]().
					Entry(&g).
					Exec(ctx, tx)).To(Succeed())
				apply(ctx, c.Key, []string{"group"}, g.Key)
				Expect(hash(ctx, &c.Key)).To(Equal(before))
			},
		)

		It(
			"Should not change when the controller moves to a project",
			func(ctx SpecContext) {
				c := create(ctx)
				before := hash(ctx, &c.Key)
				p := project.Project{Key: uuid.New(), Name: "Plant"}
				Expect(gorp.NewCreate[project.Key, *project.Project]().
					Entry(&p).
					Exec(ctx, tx)).To(Succeed())
				apply(ctx, c.Key, []string{"project"}, p.Key)
				Expect(hash(ctx, &c.Key)).To(Equal(before))
			},
		)

		It(
			"Should hash no controller and a missing controller alike",
			func(ctx SpecContext) {
				c := create(ctx)
				missing := hash(ctx, new(uuid.New()))
				Expect(missing).To(Equal(hash(ctx, nil)))
				Expect(missing).ToNot(Equal(hash(ctx, &c.Key)))
			},
		)
	})

	It("Should refuse to delete a rack that holds a controller", func(ctx SpecContext) {
		other := createRack(ctx, rack.IntegrationLogix)
		c := newController(other)
		Expect(svc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, other)).To(MatchError(
			ContainSubstring("because logix_controller %s references it", c.Key),
		))
		Expect(retrieve(ctx, c.Key).Rack).To(Equal(other))
	})

	Describe("Resources", func() {
		It("Should name a controller by its resource ID", func(ctx SpecContext) {
			c := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{c.ResourceID()})).
				To(Equal([]resource.Resource{{ID: c.ResourceID(), Name: c.Name}}))
		})

		It("Should find a controller by its name", func(ctx SpecContext) {
			c := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: c.Name, Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(c.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeLogixController,
				Key:  "plc",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("OrderBy", func() {
		var (
			breaker controller.Controller
			prefix  string
		)
		BeforeEach(func(ctx SpecContext) {
			prefix = uuid.New().String()
			var created []controller.Key
			// A sorted walk reads committed entries, so the controllers commit. The
			// spec's transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := enableLogix(ctx, tx, rackSvc); err != nil {
					return err
				}
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					c := newController(rackSvc.EmbeddedKey)
					c.Name = prefix + name
					if err := svc.NewWriter(tx).Create(ctx, &c); err != nil {
						return err
					}
					created = append(created, c.Key)
					breaker = c
				}
				return nil
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, created...)
				})).To(Succeed())
			})
		})
		names := func(ctx SpecContext, o controller.Order) []string {
			GinkgoHelper()
			var res []controller.Controller
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, db)).
				To(Succeed())
			return lo.FilterMap(
				res,
				func(c controller.Controller, _ int) (string, bool) {
					return strings.CutPrefix(c.Name, prefix)
				},
			)
		}
		svctestutil.DescribeNameOrder(
			"controllers",
			controller.OrderByName,
			func(dir gorp.Direction) controller.Order {
				return controller.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)
	})

	racktestutil.DescribeGroups(
		"controller",
		func() racktestutil.Groups[controller.Key, controller.Action] {
			return racktestutil.Groups[controller.Key, controller.Action]{
				Tx:           tx,
				Racks:        rackSvc,
				Integrations: []rack.Integration{rack.IntegrationLogix},
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (controller.Key, rack.Key, error) {
					e := newController(rackSvc.EmbeddedKey)
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) controller.Action {
					return controller.NewSetAction(
						controller.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key controller.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})
