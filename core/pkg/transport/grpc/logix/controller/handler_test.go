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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/api/logix/controller/pb"
	svccontroller "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	controllerpb "github.com/synnaxlabs/synnax/pkg/service/logix/controller/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	grpccontroller "github.com/synnaxlabs/synnax/pkg/transport/grpc/logix/controller"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

func newController() svccontroller.Controller {
	return svccontroller.Controller{
		Rack:    rack.NewKey(1, 2),
		Name:    "PLC",
		Address: net.Address{Host: "plc.local"},
		Path:    "1,0",
		Reads:   []svccontroller.Read{},
		Writes:  []svccontroller.Write{},
	}
}

var _ = Describe("Create", func() {
	It(
		"Should decode the controllers and encode the created controllers",
		func(ctx SpecContext) {
			key := uuid.New()
			srv := newController()
			var received controller.CreateRequest
			transport.LogixControllerCreate.BindHandler(func(
				_ context.Context,
				req controller.CreateRequest,
			) (controller.CreateResponse, error) {
				received = req
				created := req.Controllers[0]
				created.Key = key
				return controller.CreateResponse{
					Controllers: []svccontroller.Controller{created},
				}, nil
			})
			client := grpccontroller.NewLogixControllerCreateServiceClient(conn)
			res := MustSucceed(client.Exec(ctx, &grpccontroller.CreateRequest{
				Controllers: MustSucceed(
					controllerpb.ControllersToPB([]svccontroller.Controller{srv}),
				),
			}))
			Expect(received.Controllers).To(Equal([]svccontroller.Controller{srv}))
			Expect(res.Controllers).To(HaveLen(1))
			Expect(res.Controllers[0].Key).To(Equal(key.String()))
		},
	)

	It("Should refuse a controller that does not decode", func(ctx SpecContext) {
		transport.LogixControllerCreate.BindHandler(func(
			context.Context,
			controller.CreateRequest,
		) (controller.CreateResponse, error) {
			return controller.CreateResponse{}, nil
		})
		client := grpccontroller.NewLogixControllerCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpccontroller.CreateRequest{
			Controllers: []*controllerpb.Controller{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["controllers"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the controllers", func(ctx SpecContext) {
		stored := newController()
		stored.Key = uuid.New()
		var received controller.RetrieveRequest
		transport.LogixControllerRetrieve.BindHandler(func(
			_ context.Context,
			req controller.RetrieveRequest,
		) (controller.RetrieveResponse, error) {
			received = req
			return controller.RetrieveResponse{
				Controllers: []svccontroller.Controller{stored},
			}, nil
		})
		where := svccontroller.Where{
			Key: &filter.Set[svccontroller.Key]{Eq: &stored.Key},
		}
		client := grpccontroller.NewLogixControllerRetrieveServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &pb.RetrieveRequest{
			Where:         MustSucceed(controllerpb.WhereToPB(where)),
			IncludeStatus: true,
		}))
		Expect(received.Where).To(Equal(&where))
		Expect(received.IncludeStatus).To(BeTrue())
		Expect(res.Controllers).To(HaveLen(1))
		Expect(controllerpb.ControllerFromPB(res.Controllers[0])).To(Equal(stored))
	})
})
