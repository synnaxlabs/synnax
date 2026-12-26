// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat       *status.Service
		channelSvc *channel.Service
		ch         channel.Keys
		rackSvc    *rack.Service
		svc        *controller.Service
		tx         gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat = env.Status
		rackSvc = env.Rack
		svc = MustOpen(controller.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			Group:   groups,
		}))
		tx = DeferClose(db.OpenTx())
		ch = createChannels(ctx, channelSvc, tx, 6)
	})

	create := func(ctx context.Context) controller.Controller {
		GinkgoHelper()
		s := newController(rackSvc.EmbeddedKey)
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key controller.Key) controller.Controller {
		GinkgoHelper()
		var s controller.Controller
		Expect(svc.NewRetrieve().
			Where(controller.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key controller.Key) controller.Status {
		GinkgoHelper()
		var s controller.Status
		Expect(stat.NewRetrieve[controller.StatusDetails]().
			Where(status.MatchOwners[controller.StatusDetails](controller.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*hardware.Config)) {
				cfg := hardware.Config{DB: db, Status: stat}
				unset(&cfg)
				Expect(controller.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *hardware.Config) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.Config) { c.Status = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := hardware.Config{DB: db}.Override(hardware.Config{
				Status: stat,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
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
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal(s.Name))
			Expect(st.Details.Controller).To(Equal(s.Key))
			Expect(st.Details.Rack).To(Equal(s.Rack))
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			s := newController(rackSvc.EmbeddedKey)
			s.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Key).To(Equal(s.Key))
		})

		It("Should refuse a key that another controller holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newController(rackSvc.EmbeddedKey)
			again.Key = s.Key
			again.Name = "Other"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
		})

		DescribeTable("Should reject an invalid controller",
			func(ctx SpecContext, change func(*controller.Controller)) {
				s := newController(rackSvc.EmbeddedKey)
				change(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).
					To(MatchError(validate.ErrValidation))
			},
			Entry("no name", func(s *controller.Controller) { s.Name = "" }),
			Entry("a missing rack", func(s *controller.Controller) { s.Rack = 999 }),
			Entry("no host", func(s *controller.Controller) { s.Address.Host = "" }),
			Entry("a host with a path", func(s *controller.Controller) {
				s.Address.Host = "plc/1"
			}),
			Entry("no path", func(s *controller.Controller) { s.Path = "" }),
			Entry("a path of one number", func(s *controller.Controller) {
				s.Path = "1"
			}),
			Entry("two reads of one channel", func(s *controller.Controller) {
				s.Reads = []controller.Read{read("Speed", ch[2]), read("Level", ch[2])}
			}),
		)

		DescribeTable("Should refuse a list that binds a tag twice",
			func(ctx SpecContext, bind func(*controller.Controller), path string) {
				s := newController(rackSvc.EmbeddedKey)
				bind(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						path+": duplicates the binding of SPEED",
					)),
				))
			},
			Entry("reads", func(s *controller.Controller) {
				s.Reads = []controller.Read{read("Speed", ch[2]), read("SPEED", ch[3])}
			}, "reads.1.tag"),
			Entry("writes", func(s *controller.Controller) {
				s.Writes = []controller.Write{
					write("Speed", ch[2]),
					write("SPEED", ch[3]),
				}
			}, "writes.1.tag"),
		)

		DescribeTable("Should refuse a binding whose key is not its channel key",
			func(ctx SpecContext, bind func(*controller.Controller), path string) {
				s := newController(rackSvc.EmbeddedKey)
				bind(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path+": must be the channel key")),
				))
			},
			Entry("reads", func(s *controller.Controller) {
				s.Reads = []controller.Read{
					{Key: "other", Tag: "Speed", Channel: ch[2]},
				}
			}, "reads.0.key"),
			Entry("writes", func(s *controller.Controller) {
				s.Writes = []controller.Write{
					{Key: "other", Tag: "Speed", Channel: ch[2]},
				}
			}, "writes.0.key"),
		)

		It("Should accept a read and a write of one tag", func(ctx SpecContext) {
			s := newController(rackSvc.EmbeddedKey)
			s.Reads = []controller.Read{read("Speed", ch[2])}
			s.Writes = []controller.Write{write("Speed", ch[3])}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
		})

		It("Should drop the binding of a deleted channel", func(ctx SpecContext) {
			s := newController(rackSvc.EmbeddedKey)
			kept := read("Level", ch[3])
			s.Reads = []controller.Read{read("Speed", ch[2]), kept}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, ch[2], false)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Reads).To(Equal(s.Reads[1:]))
		})

		DescribeTable("Should accept a host",
			func(ctx SpecContext, host string) {
				s := newController(rackSvc.EmbeddedKey)
				s.Address.Host = host
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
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
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set([]string{"name"}, "Mixer"))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Name).To(Equal("Mixer"))
			Expect(retrieveStatus(ctx, s.Key).Name).To(Equal("Mixer"))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			move := set([]string{"rack"}, other.Key)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, move)).To(Succeed())
			Expect(retrieveStatus(ctx, s.Key).Details.Rack).To(Equal(other.Key))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(stat.NewWriter(tx).Delete(ctx, retrieveStatus(ctx, s.Key).Key)).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set([]string{"name"}, "Mixer"))).
				To(Succeed())
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal("Mixer"))
		})

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			w := svc.NewWriter(tx)
			Expect(w.Apply(ctx, s.Key, set([]string{"name"}, "Mixer"))).To(Succeed())
			Expect(w.Apply(
				ctx,
				s.Key,
				set([]string{"reads"}, []controller.Read{read("Speed", ch[2])}),
			)).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Name).To(Equal("Mixer"))
			Expect(got.Reads).To(Equal([]controller.Read{read("Speed", ch[2])}))
			Expect(got.Address).To(Equal(s.Address))
		})

		insert := func(list string, binding any) controller.Action {
			return controller.NewInsertAction(controller.InsertPayload{
				Path:  []string{list},
				Value: binding,
				After: new(""),
			})
		}

		It("Should keep the bindings that separate dispatches insert", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			w := svc.NewWriter(tx)
			firstRead, secondRead := read("Speed", ch[1]), read("Level", ch[2])
			firstWrite, secondWrite := write("Start", ch[3]), write("Stop", ch[4])
			Expect(w.Apply(
				ctx,
				s.Key,
				insert("reads", firstRead),
				insert("writes", firstWrite),
			)).To(Succeed())
			Expect(w.Apply(
				ctx,
				s.Key,
				insert("reads", secondRead),
				insert("writes", secondWrite),
			)).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Reads).To(Equal([]controller.Read{firstRead, secondRead}))
			Expect(got.Writes).To(Equal([]controller.Write{firstWrite, secondWrite}))
		})

		It("Should refuse an insert of a read of a channel that another read holds",
			func(ctx SpecContext) {
				s := create(ctx)
				w := svc.NewWriter(tx)
				first := read("Speed", ch[1])
				Expect(w.Apply(ctx, s.Key, insert("reads", first))).To(Succeed())
				second := read("Level", ch[1])
				second.Key = "second"
				Expect(w.Apply(ctx, s.Key, insert("reads", second))).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("reads.1.channel")),
						MatchError(ContainSubstring("must be unique")),
					))
				Expect(retrieve(ctx, s.Key).Reads).To(Equal([]controller.Read{first}))
			},
		)

		It("Should refuse an insert of a tag that another write holds", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			w := svc.NewWriter(tx)
			first := write("Start", ch[1])
			Expect(w.Apply(ctx, s.Key, insert("writes", first))).To(Succeed())
			Expect(w.Apply(ctx, s.Key, insert("writes", write("start", ch[2])))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("duplicates the binding of start")),
				))
			Expect(retrieve(ctx, s.Key).Writes).To(Equal([]controller.Write{first}))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should apply none of the actions when one fails", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				s.Key,
				set([]string{"name"}, "Mixer"),
				set([]string{"name"}, ""),
			)).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				s.Key,
				controller.NewCreateAction(controller.CreatePayload{Controller: s}),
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
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(controller.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st controller.Status
			Expect(stat.NewRetrieve[controller.StatusDetails]().
				Where(status.MatchOwners[controller.StatusDetails](controller.ResourceID(s.Key))).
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
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, path, value)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry("host", []string{"address", "host"}, "10.0.0.6"),
			Entry("port", []string{"address", "port"}, 44819),
			Entry("path", []string{"path"}, "1,3"),
		)

		It("Should not change with a rename", func(ctx SpecContext) {
			s := create(ctx)
			before := hash(ctx, &s.Key)
			apply(ctx, s.Key, []string{"name"}, "Renamed")
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

		It(
			"Should not change with the channels of the controller",
			func(ctx SpecContext) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				reads := []controller.Read{read("Speed", ch[2])}
				apply(ctx, s.Key, []string{"reads"}, reads)
				apply(
					ctx,
					s.Key,
					[]string{"writes"},
					[]controller.Write{write("Start", ch[3])},
				)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
		)

		It(
			"Should not change when the controller moves to a group",
			func(ctx SpecContext) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				g := group.Group{
					Key:    uuid.New(),
					Name:   "Pumps",
					Parent: new(s.Rack.ResourceID()),
					Scope:  resource.TypeDevice,
				}
				Expect(gorp.NewCreate[group.Key, *group.Group]().
					Entry(&g).
					Exec(ctx, tx)).To(Succeed())
				apply(ctx, s.Key, []string{"group"}, g.Key)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
		)

		It(
			"Should hash no controller and a missing controller alike",
			func(ctx SpecContext) {
				s := create(ctx)
				missing := hash(ctx, new(uuid.New()))
				Expect(missing).To(Equal(hash(ctx, nil)))
				Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
			},
		)
	})

	It("Should refuse to delete a rack that holds a controller", func(ctx SpecContext) {
		other := rack.Rack{Name: "Other"}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		s := newController(rackSvc.EmbeddedKey)
		s.Rack = other.Key
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, other.Key)).To(MatchError(
			ContainSubstring("because logix_controller %s references it", s.Key),
		))
		Expect(retrieve(ctx, s.Key).Rack).To(Equal(other.Key))
	})

	Describe("Resources", func() {
		It("Should name a controller by its resource ID", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should find a controller by its name", func(ctx SpecContext) {
			s := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "boiler", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(s.ResourceID()))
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
			// spec's
			// transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					s := newController(rackSvc.EmbeddedKey)
					s.Name = prefix + name
					if err := svc.NewWriter(tx).Create(ctx, &s); err != nil {
						return err
					}
					created = append(created, s.Key)
					breaker = s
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
				func(s controller.Controller, _ int) (string, bool) {
					return strings.CutPrefix(s.Name, prefix)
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
				Tx:    tx,
				Racks: rackSvc,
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
