// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		env     *racktestutil.Services
		svc     *server.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		svc = MustOpen(server.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})

	newServer := func() server.Server {
		return server.Server{
			Rack:    rackKey,
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
	}
	create := func(ctx context.Context) server.Server {
		GinkgoHelper()
		s := newServer()
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key server.Key) (server.Status, error) {
		var s server.Status
		err := env.Status.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](server.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[server.Key, *server.Server] {
		return svctestutil.Handles[server.Key, *server.Server]{
			Tx: tx,
			New: func(name string, h handle.Handle) *server.Server {
				r := newServer()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *server.Server) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *server.Server) error {
				return svc.NewWriter(tx).Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key server.Key,
				h handle.Handle,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
					server.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*server.Server, error) {
				match, err := server.MatchWhere(server.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []server.Server
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[server.Key]{
				Keys: []server.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the server, and write a pending status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal("PLC"))
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Details).
				To(Equal(server.StatusDetails{Rack: rackKey, Server: s.Key}))
		})

		It("Should refuse an address with port zero", func(ctx SpecContext) {
			s := newServer()
			s.Address.Port = 0
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("address.port")),
			))
		})

		It("Should refuse a server on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Rack = rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
		})

		It("Should refuse a key that another server holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newServer()
			again.Key = s.Key
			again.Name = "Other"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Apply", func() {
		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should set the port and keep the host", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"address", "port"}, 503))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Address).
				To(Equal(net.Endpoint{Host: "10.0.0.5", Port: 503}))
		})

		It("Should rename the status with the server", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Pump PLC"))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Name).To(Equal("Pump PLC"))
		})

		It("Should move the status with the server to another rack", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"rack"}, other.Key))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Details.Rack).
				To(Equal(other.Key))
		})

		It("Should refuse to remove the port", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, server.NewRemoveAction(
				server.RemovePayload{Path: []string{"address"}, Key: "port"},
			))).To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, s.Key).Address.Port).To(BeEquivalentTo(502))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, server.NewCreateAction(
				server.CreatePayload{Server: s},
			))).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).
				Apply(ctx, uuid.New(), set([]string{"name"}, "PLC"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Hash", func() {
		hash := func(ctx context.Context, key *server.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key server.Key, a server.Action) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the server table", func() {
			Expect(server.HashedTables()).To(ConsistOf("tcp_server"))
		})

		DescribeTable("Should change with an edit to the connection",
			func(ctx SpecContext, a server.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry("host", set([]string{"address", "host"}, "10.0.0.6")),
			Entry("port", set([]string{"address", "port"}, 503)),
		)

		DescribeTable(
			"Should not change with an edit that leaves the connection",
			func(ctx SpecContext, a server.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
			Entry("a rename", set([]string{"name"}, "Renamed")),
			Entry(
				"the channels of reads",
				set(
					[]string{"reads"},
					map[string]server.ReadChannels{"entry#message": {}},
				),
			),
			Entry(
				"the channels of writes",
				set(
					[]string{"writes"},
					map[string]server.WriteChannel{"target#cmd": {}},
				),
			),
		)

		It("Should not change when the server moves to a group", func(ctx SpecContext) {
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
			apply(ctx, s.Key, set([]string{"group"}, g.Key))
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

		It("Should hash no server and a missing server alike", func(ctx SpecContext) {
			s := create(ctx)
			missing := hash(ctx, new(uuid.New()))
			Expect(missing).To(Equal(hash(ctx, nil)))
			Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
		})
	})

	Describe("Delete", func() {
		It("Should remove the server and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(server.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, s.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a server from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newServer()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("tcp_server")))
		})

		It("Should succeed for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Resources", func() {
		It("Should name each server by its name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeTCPServer,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("OrderBy", func() {
		var breaker server.Server
		BeforeEach(func(ctx SpecContext) {
			// A sorted walk reads committed entries, so the servers commit. The spec's
			// transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					s := newServer()
					s.Name = name
					if err := svc.NewWriter(tx).Create(ctx, &s); err != nil {
						return err
					}
					breaker = s
				}
				return nil
			})).To(Succeed())
		})
		names := func(ctx SpecContext, o server.Order) []string {
			GinkgoHelper()
			var res []server.Server
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, env.DB)).
				To(Succeed())
			return lo.Map(res, func(s server.Server, _ int) string { return s.Name })
		}
		svctestutil.DescribeNameOrder(
			"servers",
			server.OrderByName,
			func(dir gorp.Direction) server.Order {
				return server.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)
	})

	racktestutil.DescribeGroups(
		"server",
		func() racktestutil.Groups[server.Key, server.Action] {
			return racktestutil.Groups[server.Key, server.Action]{
				Tx:    tx,
				Racks: env.Rack,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (server.Key, rack.Key, error) {
					e := newServer()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) server.Action {
					return server.NewSetAction(
						server.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key server.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})

var _ = Describe("Channels", func() {
	var (
		channelSvc *channel.Service
		ch         channel.Keys
		svc        *server.Service
		rackKey    rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat := env.Status
		rackSvc := env.Rack
		rackKey = rackSvc.EmbeddedKey
		svc = MustOpen(
			server.OpenService(ctx, hardware.Config{DB: db, Status: stat}),
		)
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		ch = MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
	})

	createWithChannels := func(ctx context.Context) server.Server {
		GinkgoHelper()
		s := server.Server{
			Rack:    rackKey,
			Name:    "PLC " + uuid.New().String(),
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
			Reads: map[string]server.ReadChannels{
				"entry#message": {
					Channels: map[string]channel.Key{"/lat": ch[1], "/lon": ch[2]},
				},
			},
			Writes: map[string]server.WriteChannel{"target#cmd": {Channel: ch[3]}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	deleteChannel := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channeltestutil.Delete(ctx, channelSvc, tx, key)
		})).To(Succeed())
	}
	apply := func(ctx context.Context, key server.Key, path string, value any) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
				server.SetPayload{Path: []string{path}, Value: value},
			))
		})).To(Succeed())
	}

	It("Should keep the channels that deploys made", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		got := retrieve(ctx, s.Key)
		Expect(got.Reads).To(Equal(s.Reads))
		Expect(got.Writes).To(Equal(s.Writes))
	})

	It("Should make the server a use that writes its read channels and reads its "+
		"command channels", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		holder := HaveField("Holder.Key", gorp.FormatKey(s.Key))
		Expect(channelSvc.Uses(ctx, db, []channel.Key{ch[1], ch[3]})).
			To(HaveExactElements(
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionWrite),
				)),
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionRead),
				)),
			))
	})

	It("Should drop a deleted field channel from its message", func(
		ctx SpecContext,
	) {
		s := createWithChannels(ctx)
		deleteChannel(ctx, ch[1])
		Expect(retrieve(ctx, s.Key).Reads["entry#message"].Channels).
			To(Equal(map[string]channel.Key{"/lon": ch[2]}))
	})

	It("Should clear a deleted command channel", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		deleteChannel(ctx, ch[3])
		Expect(retrieve(ctx, s.Key).Writes["target#cmd"].Channel).To(BeZero())
	})

	It("Should replace the reads as one set", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		reads := map[string]server.ReadChannels{
			"entry#other": {
				Channels: map[string]channel.Key{"/alt": ch[2]},
			},
		}
		apply(ctx, s.Key, "reads", reads)
		Expect(retrieve(ctx, s.Key).Reads).To(Equal(reads))
	})

	It("Should replace the writes as one set", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		writes := map[string]server.WriteChannel{"target#other": {Channel: ch[2]}}
		apply(ctx, s.Key, "writes", writes)
		Expect(retrieve(ctx, s.Key).Writes).To(Equal(writes))
	})

	It("Should set one entry of the reads and keep the others", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		read := server.ReadChannels{
			Channels: map[string]channel.Key{"/alt": ch[2]},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, server.NewSetAction(
				server.SetPayload{Path: []string{"reads", "entry#other"}, Value: read},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Reads).To(Equal(map[string]server.ReadChannels{
			"entry#message": s.Reads["entry#message"],
			"entry#other":   read,
		}))
	})

	It("Should remove one entry of the writes and keep the others", func(
		ctx SpecContext,
	) {
		s := createWithChannels(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.NewWriter(tx).Apply(ctx, s.Key, server.NewSetAction(
				server.SetPayload{
					Path:  []string{"writes", "target#valve"},
					Value: server.WriteChannel{Channel: ch[2]},
				},
			)); err != nil {
				return err
			}
			return svc.NewWriter(tx).Apply(ctx, s.Key, server.NewRemoveAction(
				server.RemovePayload{Path: []string{"writes"}, Key: "target#cmd"},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Writes).To(Equal(map[string]server.WriteChannel{
			"target#valve": {Channel: ch[2]},
		}))
	})

	It("Should detach a channel that a whole-map patch adds", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		apply(ctx, s.Key, "writes", map[string]server.WriteChannel{
			"target#other": {Channel: ch[2]},
		})
		deleteChannel(ctx, ch[2])
		Expect(retrieve(ctx, s.Key).Writes["target#other"].Channel).To(BeZero())
	})
})
