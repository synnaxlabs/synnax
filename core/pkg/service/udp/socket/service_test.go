// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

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
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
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
		svc     *socket.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		svc = MustOpen(socket.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})

	newSocket := func() socket.Socket {
		return socket.Socket{
			Rack:   rackKey,
			Name:   "Telemetry downlink",
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}
	}
	create := func(ctx context.Context) socket.Socket {
		GinkgoHelper()
		s := newSocket()
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key socket.Key) socket.Socket {
		GinkgoHelper()
		var s socket.Socket
		Expect(svc.NewRetrieve().
			Where(socket.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key socket.Key) (socket.Status, error) {
		var s socket.Status
		err := env.Status.NewRetrieve[socket.StatusDetails]().
			Where(status.MatchOwners[socket.StatusDetails](socket.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) socket.Action {
		return socket.NewSetAction(socket.SetPayload{Path: path, Value: value})
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[socket.Key, *socket.Socket] {
		return svctestutil.Handles[socket.Key, *socket.Socket]{
			Tx: tx,
			New: func(name string, h handle.Handle) *socket.Socket {
				r := newSocket()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *socket.Socket) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *socket.Socket) error {
				return svc.NewWriter(tx).Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key socket.Key,
				h handle.Handle,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, socket.NewSetAction(
					socket.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*socket.Socket, error) {
				match, err := socket.MatchWhere(socket.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []socket.Socket
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[socket.Key]{
				Keys: []socket.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the socket, and write an unmonitored status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal("Telemetry downlink"))
			Expect(st.Variant).To(Equal(status.VariantDisabled))
			Expect(st.Message).To(Equal("Connection not monitored"))
			Expect(st.Details).
				To(Equal(socket.StatusDetails{Rack: rackKey, Socket: s.Key}))
		})

		It("Should refuse a local address that is not an IP address", func(
			ctx SpecContext,
		) {
			s := newSocket()
			s.Local.Host = new("localhost")
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("Host must be an IP address")),
			))
		})

		It("Should refuse a socket with no local port and no remote", func(
			ctx SpecContext,
		) {
			s := newSocket()
			s.Local.Port = nil
			s.Remote = nil
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("local.port")),
			))
		})

		It("Should refuse a socket on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := newSocket()
			s.Rack = rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
		})

		It("Should refuse a key that another socket holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newSocket()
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

		It("Should set the remote port and keep the host", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"remote", "port"}, 7000))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Remote).
				To(Equal(&net.Endpoint{Host: "10.0.0.5", Port: 7000}))
		})

		It("Should rename the status with the socket", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Uplink"))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Name).To(Equal("Uplink"))
		})

		It("Should move the status with the socket to another rack", func(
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

		It("Should refuse to remove the remote of a socket with no local port", func(
			ctx SpecContext,
		) {
			s := newSocket()
			s.Local.Port = nil
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewRemoveAction(
				socket.RemovePayload{Key: "remote"},
			))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("local.port")),
			))
			Expect(retrieve(ctx, s.Key).Remote).To(Equal(s.Remote))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewCreateAction(
				socket.CreatePayload{Socket: s},
			))).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing socket", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).
				Apply(ctx, uuid.New(), set([]string{"name"}, "Uplink"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("OrderBy", func() {
		var (
			middle socket.Socket
			keys   []socket.Key
		)
		BeforeEach(func(ctx SpecContext) {
			names := []string{"Valve", "amber", "Breaker"}
			keys = make([]socket.Key, 0, len(names))
			for _, name := range names {
				s := newSocket()
				s.Name = name
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
				keys = append(keys, s.Key)
				middle = s
			}
			// An ordered retrieve reads only committed index state.
			Expect(tx.Commit(ctx)).To(Succeed())
		})
		names := func(ctx SpecContext, o socket.Order) []string {
			GinkgoHelper()
			var res []socket.Socket
			Expect(svc.NewRetrieve().
				Where(socket.MatchKeys(keys...)).
				OrderBy(o).
				Entries(&res).
				Exec(ctx, env.DB)).To(Succeed())
			return lo.Map(res, func(s socket.Socket, _ int) string { return s.Name })
		}

		svctestutil.DescribeNameOrder(
			"sockets",
			socket.OrderByName,
			func(dir gorp.Direction) socket.Order {
				return socket.OrderByNameAfter(dir, middle.Name, middle.Key)
			},
			names,
		)

		DescribeTable(
			"Should match names in their exact case",
			func(ctx SpecContext, match, expected []string) {
				var res []socket.Socket
				Expect(svc.NewRetrieve().
					Where(socket.MatchNames(match...)).
					Entries(&res).
					Exec(ctx, env.DB)).To(Succeed())
				Expect(lo.Map(res, func(s socket.Socket, _ int) string {
					return s.Name
				})).To(ConsistOf(expected))
			},
			Entry(
				"the same case",
				[]string{"Valve", "amber"},
				[]string{"Valve", "amber"},
			),
			Entry("another case", []string{"VALVE", "Amber"}, []string{}),
		)
	})

	Describe("Hash", func() {
		hash := func(ctx context.Context, key *socket.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key socket.Key, a socket.Action) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the socket table", func() {
			Expect(socket.HashedTables()).To(ConsistOf("udp_socket"))
		})

		DescribeTable(
			"Should change with an edit to the connection",
			func(ctx SpecContext, a socket.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry("local port", set([]string{"local", "port"}, 5021)),
			Entry(
				"remote endpoint",
				set(
					[]string{"remote"},
					map[string]any{"host": "10.0.0.6", "port": 5021},
				),
			),
		)

		DescribeTable(
			"Should not change with an edit that leaves the connection",
			func(ctx SpecContext, a socket.Action) {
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
					map[string]socket.ReadChannels{"entry#message": {}},
				),
			),
			Entry(
				"the channels of writes",
				set(
					[]string{"writes"},
					map[string]socket.WriteChannel{"target#cmd": {}},
				),
			),
		)

		It("Should not change when the socket moves to a group", func(ctx SpecContext) {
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

		It("Should hash no socket and a missing socket alike", func(ctx SpecContext) {
			s := create(ctx)
			missing := hash(ctx, new(uuid.New()))
			Expect(missing).To(Equal(hash(ctx, nil)))
			Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
		})
	})

	Describe("Delete", func() {
		It("Should remove the socket and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(socket.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, s.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a socket from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newSocket()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("udp_socket")))
		})

		It("Should succeed for a missing socket", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Resources", func() {
		It("Should name each socket by its name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeUDPSocket,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	racktestutil.DescribeGroups(
		"socket",
		func() racktestutil.Groups[socket.Key, socket.Action] {
			return racktestutil.Groups[socket.Key, socket.Action]{
				Tx:    tx,
				Racks: env.Rack,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (socket.Key, rack.Key, error) {
					e := newSocket()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) socket.Action {
					return socket.NewSetAction(
						socket.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key socket.Key) *group.Key {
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
		svc        *socket.Service
		rackKey    rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat := env.Status
		rackSvc := env.Rack
		rackKey = rackSvc.EmbeddedKey
		svc = MustOpen(socket.OpenService(
			ctx,
			hardware.Config{DB: db, Status: stat},
		))
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		ch = MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
	})

	createWithChannels := func(ctx context.Context) socket.Socket {
		GinkgoHelper()
		s := socket.Socket{
			Rack:   rackKey,
			Name:   "Telemetry downlink " + uuid.New().String(),
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
			Reads: map[string]socket.ReadChannels{
				"entry#message": {
					Channels: map[string]channel.Key{"/lat": ch[1], "/lon": ch[2]},
				},
			},
			Writes: map[string]socket.WriteChannel{"target#cmd": {Channel: ch[3]}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key socket.Key) socket.Socket {
		GinkgoHelper()
		var s socket.Socket
		Expect(svc.NewRetrieve().
			Where(socket.MatchKeys(key)).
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

	It("Should keep the channels that deploys made", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		got := retrieve(ctx, s.Key)
		Expect(got.Reads).To(Equal(s.Reads))
		Expect(got.Writes).To(Equal(s.Writes))
	})

	It("Should make the socket a use that writes its read channels and reads its "+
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
		reads := map[string]socket.ReadChannels{
			"entry#other": {
				Channels: map[string]channel.Key{"/alt": ch[2]},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewSetAction(
				socket.SetPayload{Path: []string{"reads"}, Value: reads},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Reads).To(Equal(reads))
	})

	DescribeTable("Should refuse a set into one entry",
		func(ctx SpecContext, path []string) {
			s := createWithChannels(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewSetAction(
					socket.SetPayload{Path: path, Value: ch[2]},
				))
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the value takes only a whole set")),
			))
			got := retrieve(ctx, s.Key)
			Expect(got.Reads).To(Equal(s.Reads))
			Expect(got.Writes).To(Equal(s.Writes))
		},
		Entry("of the reads", []string{"reads", "entry#message", "index"}),
		Entry("of the writes", []string{"writes", "target#cmd", "channel"}),
	)

	It("Should replace the writes as one set", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		writes := map[string]socket.WriteChannel{"target#other": {Channel: ch[2]}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewSetAction(
				socket.SetPayload{Path: []string{"writes"}, Value: writes},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Writes).To(Equal(writes))
	})
})
