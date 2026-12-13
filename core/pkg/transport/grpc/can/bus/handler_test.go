// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/can/bus/pb"
	svcbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	buspb "github.com/synnaxlabs/synnax/pkg/service/can/bus/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	grpcbus "github.com/synnaxlabs/synnax/pkg/transport/grpc/can/bus"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

func newBus() svcbus.Bus {
	return svcbus.Bus{
		Rack:    rack.NewKey(1, 2),
		Name:    "Engine bus",
		Adapter: svcbus.Adapter{Variant: svcbus.SocketcanAdapter{Interface: "can0"}},
		Bitrate: 500000,
	}
}

var _ = Describe("Create", func() {
	It("Should decode the buses and encode the created buses", func(ctx SpecContext) {
		key := uuid.New()
		p := newBus()
		var received bus.CreateRequest
		transport.CANBusCreate.BindHandler(func(
			_ context.Context,
			req bus.CreateRequest,
		) (bus.CreateResponse, error) {
			received = req
			created := req.Buses[0]
			created.Key = key
			return bus.CreateResponse{Buses: []svcbus.Bus{created}}, nil
		})
		client := grpcbus.NewCANBusCreateServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &grpcbus.CreateRequest{
			Buses: MustSucceed(buspb.BusesToPB([]svcbus.Bus{p})),
		}))
		Expect(received.Buses).To(Equal([]svcbus.Bus{p}))
		Expect(res.Buses).To(HaveLen(1))
		Expect(res.Buses[0].Key).To(Equal(key.String()))
	})

	It("Should refuse a bus that does not decode", func(ctx SpecContext) {
		transport.CANBusCreate.BindHandler(func(
			context.Context,
			bus.CreateRequest,
		) (bus.CreateResponse, error) {
			return bus.CreateResponse{}, nil
		})
		client := grpcbus.NewCANBusCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpcbus.CreateRequest{
			Buses: []*buspb.Bus{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["buses"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the buses", func(ctx SpecContext) {
		stored := newBus()
		stored.Key = uuid.New()
		var received bus.RetrieveRequest
		transport.CANBusRetrieve.BindHandler(func(
			_ context.Context,
			req bus.RetrieveRequest,
		) (bus.RetrieveResponse, error) {
			received = req
			return bus.RetrieveResponse{Buses: []svcbus.Bus{stored}}, nil
		})
		where := svcbus.Where{Key: &filter.Set[svcbus.Key]{Eq: &stored.Key}}
		client := grpcbus.NewCANBusRetrieveServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &pb.RetrieveRequest{
			Where:         MustSucceed(buspb.WhereToPB(where)),
			IncludeStatus: true,
		}))
		Expect(received.Where).To(Equal(&where))
		Expect(received.IncludeStatus).To(BeTrue())
		Expect(res.Buses).To(HaveLen(1))
		Expect(buspb.BusFromPB(res.Buses[0])).To(Equal(stored))
	})
})
