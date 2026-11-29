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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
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
		stat    *status.Service
		rackSvc *rack.Service
		svc     *socket.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(group.OpenService(ctx, group.ServiceConfig{DB: db}))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		rackKey = rackSvc.EmbeddedKey
		svc = MustOpen(socket.OpenService(ctx, socket.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
	})

	newSocket := func() socket.Socket {
		return socket.Socket{
			Rack:      rackKey,
			Name:      "Telemetry downlink",
			LocalPort: new(uint16(5020)),
			Remote:    &net.Address{Host: "10.0.0.5", Port: new(uint16(6000))},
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
		err := stat.NewRetrieve[socket.StatusDetails]().
			Where(status.MatchOwners[socket.StatusDetails](socket.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) socket.Action {
		return socket.NewSetAction(socket.SetPayload{Path: path, Value: value})
	}

	Describe("Create", func() {
		It("Should mint a key, store the socket, and write an unknown status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal("Telemetry downlink"))
			Expect(st.Variant).To(Equal(status.VariantWarning))
			Expect(st.Message).To(Equal("Status unknown"))
			Expect(st.Details).
				To(Equal(socket.StatusDetails{Rack: rackKey, Socket: s.Key}))
		})

		It("Should refuse a local address that is not an IP address", func(
			ctx SpecContext,
		) {
			s := newSocket()
			s.LocalAddress = new("localhost")
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("local_address")),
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
	})

	Describe("Apply", func() {
		It("Should set the remote port and keep the host", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"remote", "port"}, 7000))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Remote).
				To(Equal(&net.Address{Host: "10.0.0.5", Port: new(uint16(7000))}))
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
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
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
			s.LocalPort = nil
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, socket.NewRemoveAction(
				socket.RemovePayload{Key: "remote"},
			))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("local_port")),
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
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newSocket()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, other.Key)).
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
})
