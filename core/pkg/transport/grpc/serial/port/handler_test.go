// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/serial/port/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	svcport "github.com/synnaxlabs/synnax/pkg/service/serial/port"
	portpb "github.com/synnaxlabs/synnax/pkg/service/serial/port/pb"
	grpcport "github.com/synnaxlabs/synnax/pkg/transport/grpc/serial/port"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

func newPort() svcport.Port {
	return svcport.Port{
		Rack: rack.NewKey(1, 2),
		Name: "GPS receiver",
		Path: "/dev/ttyUSB0",
		Line: svcport.Line{
			BaudRate:    9600,
			DataBits:    8,
			Parity:      svcport.ParityNone,
			StopBits:    svcport.StopBitsOne,
			FlowControl: svcport.FlowControlNone,
		},
	}
}

var _ = Describe("Create", func() {
	It("Should decode the ports and encode the created ports", func(ctx SpecContext) {
		key := uuid.New()
		p := newPort()
		var received port.CreateRequest
		transport.SerialPortCreate.BindHandler(func(
			_ context.Context,
			req port.CreateRequest,
		) (port.CreateResponse, error) {
			received = req
			created := req.Ports[0]
			created.Key = key
			return port.CreateResponse{Ports: []svcport.Port{created}}, nil
		})
		client := grpcport.NewSerialPortCreateServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &grpcport.CreateRequest{
			Ports: MustSucceed(portpb.PortsToPB([]svcport.Port{p})),
		}))
		Expect(received.Ports).To(Equal([]svcport.Port{p}))
		Expect(res.Ports).To(HaveLen(1))
		Expect(res.Ports[0].Key).To(Equal(key.String()))
	})

	It("Should refuse a port that does not decode", func(ctx SpecContext) {
		transport.SerialPortCreate.BindHandler(func(
			context.Context,
			port.CreateRequest,
		) (port.CreateResponse, error) {
			return port.CreateResponse{}, nil
		})
		client := grpcport.NewSerialPortCreateServiceClient(conn)
		Expect(client.Exec(ctx, &grpcport.CreateRequest{
			Ports: []*portpb.Port{{Key: "bad"}},
		})).Error().To(MatchError(ContainSubstring(`"path":["ports"]`)))
	})
})

var _ = Describe("Retrieve", func() {
	It("Should decode the request and encode the ports", func(ctx SpecContext) {
		stored := newPort()
		stored.Key = uuid.New()
		var received port.RetrieveRequest
		transport.SerialPortRetrieve.BindHandler(func(
			_ context.Context,
			req port.RetrieveRequest,
		) (port.RetrieveResponse, error) {
			received = req
			return port.RetrieveResponse{Ports: []svcport.Port{stored}}, nil
		})
		where := svcport.Where{Key: &filter.Set[svcport.Key]{Eq: &stored.Key}}
		client := grpcport.NewSerialPortRetrieveServiceClient(conn)
		res := MustSucceed(client.Exec(ctx, &pb.RetrieveRequest{
			Where:         MustSucceed(portpb.WhereToPB(where)),
			IncludeStatus: true,
		}))
		Expect(received.Where).To(Equal(&where))
		Expect(received.IncludeStatus).To(BeTrue())
		Expect(res.Ports).To(HaveLen(1))
		Expect(portpb.PortFromPB(res.Ports[0])).To(Equal(stored))
	})
})
