// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fmock "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	. "github.com/synnaxlabs/x/testutil"
)

// routedServer is a unary server that knows the path of its route, as the servers of
// the HTTP transport do.
type routedServer struct {
	*fmock.UnaryServer[labelsRequest, labelsResponse]
	path string
}

func (s *routedServer) Route() string { return s.path }

var _ = Describe("Replayable", func() {
	var (
		binder  *bind.Service
		network *fmock.Network[labelsRequest, labelsResponse]
	)
	BeforeEach(func() {
		binder = MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           svc.TaskHolders,
			DB:                db,
			RBAC:              svc.RBAC,
			Held:              []string{"held"},
		}))
		network = fmock.NewNetwork[labelsRequest, labelsResponse]()
	})
	routed := func(path string) *routedServer {
		return &routedServer{UnaryServer: network.UnaryServer(""), path: path}
	}
	retrieve := func(
		context.Context,
		bind.Snapshot,
		labelsRequest,
	) (labelsResponse, error) {
		return labelsResponse{Labels: []label.Label{{Name: "read"}}}, nil
	}
	create := func(
		context.Context,
		gorp.Tx,
		labelsRequest,
	) (labelsResponse, error) {
		return labelsResponse{}, nil
	}
	replay := func() bind.Replay[labelsResponse, label.Key] {
		return bind.Replay[labelsResponse, label.Key]{Index: svc.Label.Idempotency()}
	}

	It("Should list no route before a bind", func() {
		Expect(binder.Replayable()).To(BeEmpty())
	})

	send := func(ctx context.Context, s *routedServer) labelsResponse {
		GinkgoHelper()
		subject := newUser(ctx).ResourceID()
		client := network.UnaryClient()
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Set("Session", auth.Session{Subject: subject})
			return next(ctx)
		}))
		return MustSucceed(client.Send(ctx, s.Address(), labelsRequest{}))
	}

	It("Should list a read as unkeyed and serve it", func(ctx SpecContext) {
		s := routed("/label/retrieve")
		bind.Retrieve(binder, s, retrieve)
		Expect(binder.Replayable()).To(Equal([]bind.Route{
			{Path: "/label/retrieve"},
		}))
		Expect(send(ctx, s).Labels).To(HaveLen(1))
	})

	It("Should list a handler as unkeyed and serve it", func(ctx SpecContext) {
		s := routed("/label/retrieve")
		read := bind.Read(binder, retrieve)
		served := 0
		bind.RetrieveHandler(binder, s, func(
			ctx context.Context,
			req labelsRequest,
		) (labelsResponse, error) {
			served++
			return read(ctx, req)
		})
		Expect(binder.Replayable()).To(Equal([]bind.Route{
			{Path: "/label/retrieve"},
		}))
		Expect(send(ctx, s).Labels).To(HaveLen(1))
		Expect(served).To(Equal(1))
	})

	It("Should list a create as keyed", func() {
		bind.Create(binder, routed("/label/create"), create, replay())
		Expect(binder.Replayable()).To(Equal([]bind.Route{
			{Path: "/label/create", Keyed: true},
		}))
	})

	It("Should sort the routes by path", func() {
		bind.Retrieve(binder, routed("/range/retrieve"), retrieve)
		bind.Create(binder, routed("/label/create"), create, replay())
		bind.Retrieve(binder, routed("/label/retrieve"), retrieve)
		Expect(binder.Replayable()).To(Equal([]bind.Route{
			{Path: "/label/create", Keyed: true},
			{Path: "/label/retrieve"},
			{Path: "/range/retrieve"},
		}))
	})

	It("Should list a route bound after an earlier call", func() {
		bind.Retrieve(binder, routed("/label/retrieve"), retrieve)
		Expect(binder.Replayable()).To(HaveLen(1))
		bind.Create(binder, routed("/label/create"), create, replay())
		Expect(binder.Replayable()).To(Equal([]bind.Route{
			{Path: "/label/create", Keyed: true},
			{Path: "/label/retrieve"},
		}))
	})

	It("Should list a route bound on two transports once", func() {
		bind.Retrieve(binder, routed("/label/retrieve"), retrieve)
		bind.Retrieve(binder, routed("/label/retrieve"), retrieve)
		Expect(binder.Replayable()).To(Equal([]bind.Route{{Path: "/label/retrieve"}}))
	})

	It("Should leave out a server that has no route", func() {
		bind.Retrieve(binder, network.UnaryServer(""), retrieve)
		bind.RetrieveHandler(
			binder,
			network.UnaryServer(""),
			bind.Read(binder, retrieve),
		)
		bind.Create(binder, network.UnaryServer(""), create, replay())
		Expect(binder.Replayable()).To(BeEmpty())
	})

	It("Should leave out a write", func() {
		s := routed("/label/delete")
		s.BindHandler(bind.Write(binder, create))
		Expect(binder.Replayable()).To(BeEmpty())
	})
})

// largeServer is a unary server whose route takes larger requests than the others.
type largeServer struct {
	*fmock.UnaryServer[labelsRequest, labelsResponse]
	route bind.LargeRoute
}

func (s *largeServer) LargeRoute() bind.LargeRoute { return s.route }

var _ = Describe("LargeRoutes", func() {
	network := fmock.NewNetwork[labelsRequest, labelsResponse]()

	It("Should list the servers that take larger requests in order", func() {
		table := bind.LargeRoute{Path: "/table/dispatch", SizeLimit: 32}
		log := bind.LargeRoute{Path: "/log/dispatch", SizeLimit: 16}
		Expect(bind.LargeRoutes(
			&largeServer{UnaryServer: network.UnaryServer(""), route: table},
			&routedServer{UnaryServer: network.UnaryServer(""), path: "/label/create"},
			&largeServer{UnaryServer: network.UnaryServer(""), route: log},
		)).To(Equal([]bind.LargeRoute{table, log}))
	})

	It("Should leave out a server that has no large route", func() {
		Expect(bind.LargeRoutes(network.UnaryServer(""))).To(BeEmpty())
	})
})
