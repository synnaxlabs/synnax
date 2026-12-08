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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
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
		svc = MustOpen(socket.OpenService(ctx, socket.ServiceConfig{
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
			Expect(retrieve(ctx, s.Key).Remote).ToNot(BeNil())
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

		DescribeTable(
			"Should walk the sockets by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				Expect(names(ctx, socket.OrderByName(dir))).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"amber", "Breaker", "Valve"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"Valve", "Breaker", "amber"},
			),
		)

		DescribeTable(
			"Should start strictly past the name and key",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				o := socket.OrderByNameAfter(dir, middle.Name, middle.Key)
				Expect(names(ctx, o)).To(Equal(expected))
			},
			Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
			Entry("descending", gorp.DirectionDesc, []string{"amber"}),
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

	Describe("Group", func() {
		It(
			"Should keep a socket only in a group under its rack",
			func(ctx SpecContext) {
				r := create(ctx)
				under := group.Group{
					Key:    uuid.New(),
					Name:   "Pumps",
					Parent: new(r.Rack.ResourceID()),
					Scope:  resource.TypeDevice,
				}
				top := group.Group{
					Key:   uuid.New(),
					Name:  "Top",
					Scope: resource.TypeDevice,
				}
				Expect(gorp.NewCreate[group.Key, group.Group]().
					Entries(&[]group.Group{under, top}).
					Exec(ctx, tx)).To(Succeed())
				move := func(g group.Key) error {
					act := socket.NewSetAction(socket.SetPayload{
						Path:  []string{"group"},
						Value: g,
					})
					return svc.NewWriter(tx).Apply(ctx, r.Key, act)
				}
				Expect(move(under.Key)).To(Succeed())
				var got socket.Socket
				Expect(svc.NewRetrieve().
					Where(socket.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(Equal(&under.Key))
				other := rack.Rack{Name: "Other"}
				Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
				toOther := socket.NewSetAction(socket.SetPayload{
					Path:  []string{"rack"},
					Value: other.Key,
				})
				Expect(svc.NewWriter(tx).Apply(ctx, r.Key, toOther)).To(Succeed())
				got = socket.Socket{}
				Expect(svc.NewRetrieve().
					Where(socket.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(BeNil())
				Expect(
					move(top.Key),
				).To(MatchError(ContainSubstring("does not sit under rack")))
				r.Key, r.Group = uuid.Nil(), &top.Key
				Expect(svc.NewWriter(tx).Create(ctx, &r)).
					To(MatchError(ContainSubstring("does not sit under rack")))
			},
		)
	})
})
