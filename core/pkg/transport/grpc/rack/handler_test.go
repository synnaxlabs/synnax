// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api/rack"
	"github.com/synnaxlabs/synnax/pkg/api/rack/pb"
	"github.com/synnaxlabs/synnax/pkg/installation"
	installationpb "github.com/synnaxlabs/synnax/pkg/installation/pb"
	svcrack "github.com/synnaxlabs/synnax/pkg/service/rack"
	rackpb "github.com/synnaxlabs/synnax/pkg/service/rack/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	updatepb "github.com/synnaxlabs/synnax/pkg/service/rack/update/pb"
	grpcrack "github.com/synnaxlabs/synnax/pkg/transport/grpc/rack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

var _ = Describe("Create", func() {
	It("Should accept a rack with no role, as the C++ client sends", func(
		ctx SpecContext,
	) {
		var received rack.CreateRequest
		transport.RackCreate.BindHandler(func(
			_ context.Context,
			req rack.CreateRequest,
		) (rack.CreateResponse, error) {
			received = req
			return rack.CreateResponse{}, nil
		})
		MustSucceed(grpcrack.NewRackCreateServiceClient(conn).Exec(
			ctx,
			&grpcrack.CreateRequest{
				Racks: []*rackpb.Rack{{Key: 65537, Name: "Driver rack"}},
			},
		))
		Expect(received.Racks).To(Equal([]rack.Rack{{Key: 65537, Name: "Driver rack"}}))
	})
})

var _ = Describe("Retrieve", func() {
	var (
		client   grpcrack.RackRetrieveServiceClient
		received rack.RetrieveRequest
	)

	BeforeEach(func() {
		client = grpcrack.NewRackRetrieveServiceClient(conn)
		received = rack.RetrieveRequest{}
		transport.RackRetrieve.BindHandler(func(
			_ context.Context,
			req rack.RetrieveRequest,
		) (rack.RetrieveResponse, error) {
			received = req
			return rack.RetrieveResponse{}, nil
		})
	})

	It("Should decode a filter tree", func(ctx SpecContext) {
		msg := rack.RetrieveRequest{
			Where: &svcrack.Where{
				Or: []svcrack.Where{
					{Key: &filter.Set[rack.Key]{In: []rack.Key{65537}}},
					{
						Integrations: &filter.Contains[svcrack.Integration]{
							Any: []svcrack.Integration{svcrack.IntegrationNI},
						},
					},
				},
				Not: &svcrack.Where{Embedded: &filter.Bool{Eq: new(true)}},
			},
			Limit:         new(uint32(10)),
			IncludeStatus: true,
		}
		MustSucceed(client.Exec(ctx, &grpcrack.RetrieveRequest{
			Request: MustSucceed(pb.RetrieveRequestToPB(msg)),
		}))
		Expect(received).To(Equal(msg))
	})

	It("Should reject a request that sends the reserved keys field", func(
		ctx SpecContext,
	) {
		b := protowire.AppendTag(nil, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, 65537)
		var decoded grpcrack.RetrieveRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(ContainSubstring(
			"sy.validation---grpc.rack.RetrieveRequest has unknown fields",
		)))
	})

	It("Should reject an unknown field inside the request", func(ctx SpecContext) {
		inner := protowire.AppendTag(nil, 99, protowire.VarintType)
		inner = protowire.AppendVarint(inner, 1)
		b := protowire.AppendTag(nil, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, inner)
		var decoded grpcrack.RetrieveRequest
		Expect(proto.Unmarshal(b, &decoded)).To(Succeed())
		Expect(client.Exec(ctx, &decoded)).Error().To(MatchError(ContainSubstring(
			"sy.validation---api.rack.pb.RetrieveRequest has unknown fields",
		)))
	})
})

var _ = Describe("Dispatch", func() {
	var (
		client   grpcrack.RackDispatchServiceClient
		received rack.DispatchRequest
	)

	BeforeEach(func() {
		client = grpcrack.NewRackDispatchServiceClient(conn)
		received = rack.DispatchRequest{}
		transport.RackDispatch.BindHandler(func(
			_ context.Context,
			req rack.DispatchRequest,
		) (rack.DispatchResponse, error) {
			received = req
			return rack.DispatchResponse{}, nil
		})
	})

	It("Should decode each action from the JSON form that HTTP takes", func(
		ctx SpecContext,
	) {
		MustSucceed(client.Exec(ctx, &grpcrack.DispatchRequest{
			Key:         65537,
			DispatchKey: "dk",
			Actions: [][]byte{
				[]byte(
					`{"type": "set", "set": {"path": ["version"], "value": "0.50.0"}}`,
				),
			},
		}))
		Expect(received).To(Equal(rack.DispatchRequest{
			Key:         65537,
			DispatchKey: "dk",
			Actions: []svcrack.Action{svcrack.NewSetAction(svcrack.SetPayload{
				Path:  []string{"version"},
				Value: "0.50.0",
			})},
		}))
	})

	It("Should reject an action that does not decode", func(ctx SpecContext) {
		Expect(client.Exec(ctx, &grpcrack.DispatchRequest{
			Key:     65537,
			Actions: [][]byte{[]byte(`{"type": 1}`)},
		})).Error().To(MatchError(ContainSubstring(`"path":["actions","0"]`)))
	})

	It("Should encode each action as JSON that decodes to the same action", func(
		ctx SpecContext,
	) {
		server, ok := transport.RackDispatch.(*fgrpc.UnaryServer[
			rack.DispatchRequest,
			*grpcrack.DispatchRequest,
			rack.DispatchResponse,
			*emptypb.Empty,
		])
		Expect(ok).To(BeTrue())
		translator, ok := server.RequestTranslator.(fgrpc.Translator[
			rack.DispatchRequest,
			*grpcrack.DispatchRequest,
		])
		Expect(ok).To(BeTrue())
		req := rack.DispatchRequest{
			Key:         65537,
			DispatchKey: "dk",
			Actions: []svcrack.Action{svcrack.NewSetAction(svcrack.SetPayload{
				Path:   []string{"version"},
				Value:  "0.2.0",
				Guards: []patch.Guard{{Path: []string{"version"}, Value: "0.1.0"}},
			})},
		}
		Expect(translator.Backward(ctx, MustSucceed(translator.Forward(ctx, req)))).
			To(Equal(req))
	})
})

var _ = Describe("WriteLog", func() {
	It("Should decode each entry", func(ctx SpecContext) {
		entries := []installation.LogEntry{
			{
				Time:    telem.TimeStamp(1_790_014_509_000_000_000),
				Level:   installation.LogLevelInfo,
				Logger:  "ethercat",
				Message: "bus started",
			},
			{
				Time:    telem.TimeStamp(1_790_014_510_000_000_000),
				Level:   installation.LogLevelError,
				Message: "bus lost",
				Error:   new("no link"),
				Fields:  new("port=1"),
			},
		}
		var received rack.WriteLogRequest
		transport.RackWriteLog.BindHandler(func(
			_ context.Context,
			req rack.WriteLogRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcrack.NewRackWriteLogServiceClient(conn).Exec(
			ctx,
			&grpcrack.WriteLogRequest{
				Entries: MustSucceed(installationpb.LogEntriesToPB(entries)),
			},
		))
		Expect(received.Entries).To(Equal(entries))
	})

	It("Should take a level that only a newer Driver knows as info", func(
		ctx SpecContext,
	) {
		var received rack.WriteLogRequest
		transport.RackWriteLog.BindHandler(func(
			_ context.Context,
			req rack.WriteLogRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcrack.NewRackWriteLogServiceClient(conn).Exec(
			ctx,
			&grpcrack.WriteLogRequest{Entries: []*installationpb.LogEntry{
				{Level: 99, Message: "new"},
				{Level: installationpb.LogLevel_LOG_LEVEL_ERROR, Message: "old"},
			}},
		))
		Expect(received.Entries).To(HaveExactElements(
			HaveField("Level", installation.LogLevelInfo),
			HaveField("Level", installation.LogLevelError),
		))
	})
})

var _ = Describe("CheckUpdate", func() {
	var (
		text = func(b []byte, field protowire.Number, v string) []byte {
			return protowire.AppendString(
				protowire.AppendTag(b, field, protowire.BytesType),
				v,
			)
		}
		flag = func(b []byte, field protowire.Number) []byte {
			return protowire.AppendVarint(
				protowire.AppendTag(b, field, protowire.VarintType),
				1,
			)
		}
	)

	// The specs write the bytes by hand, so a schema change that moves a field fails.
	It("Should read the check of a newer Driver, and ignore a field it does not know",
		func(ctx SpecContext) {
			var received update.Check
			transport.RackCheckUpdate.BindHandler(func(
				_ context.Context,
				check update.Check,
			) (update.Answer, error) {
				received = check
				return update.Answer{}, nil
			})
			instance, key := uuid.New(), uuid.New()
			b := text(nil, 1, "0.64.0")
			b = text(b, 2, "linux")
			b = text(b, 3, instance.String())
			b = flag(b, 4)
			b = text(b, 5, key.String())
			b = flag(b, 6)
			b = text(b, 7, string(text(text(nil, 1, "Failed"), 2, "Disk full")))
			b = text(b, 99, "new in 0.64")
			var check updatepb.Check
			Expect(proto.Unmarshal(b, &check)).To(Succeed())
			MustSucceed(
				grpcrack.NewRackCheckUpdateServiceClient(conn).Exec(ctx, &check),
			)
			Expect(received).To(Equal(update.Check{
				Version:   "0.64.0",
				Platform:  "linux",
				Instance:  instance,
				Updatable: true,
				Request:   &key,
				Stopping:  true,
				Failure: &update.Failure{
					Message:     "Failed",
					Description: "Disk full",
				},
			}))
		},
	)

	It("Should answer in bytes that a Driver of another minor reads", func(
		ctx SpecContext,
	) {
		request := update.Request{
			Key:     uuid.New(),
			Version: "0.63.1",
			Tasks:   []uuid.UUID{uuid.New()},
		}
		transport.RackCheckUpdate.BindHandler(func(
			context.Context,
			update.Check,
		) (update.Answer, error) {
			return update.Answer{Version: new("0.63.1"), Request: &request}, nil
		})
		res := MustSucceed(grpcrack.NewRackCheckUpdateServiceClient(conn).Exec(
			ctx,
			&updatepb.Check{Instance: uuid.New().String()},
		))
		inner := text(nil, 1, request.Key.String())
		inner = text(inner, 2, "0.63.1")
		inner = text(inner, 3, request.Tasks[0].String())
		Expect(proto.MarshalOptions{Deterministic: true}.Marshal(res)).
			To(Equal(text(text(nil, 1, "0.63.1"), 2, string(inner))))
	})
})

var _ = Describe("Invalid keys", func() {
	It("Should reject a created rack with a bad group key", func(ctx SpecContext) {
		transport.RackCreate.BindHandler(func(
			context.Context,
			rack.CreateRequest,
		) (rack.CreateResponse, error) {
			return rack.CreateResponse{}, nil
		})
		Expect(grpcrack.NewRackCreateServiceClient(conn).Exec(
			ctx,
			&grpcrack.CreateRequest{Racks: []*rackpb.Rack{{Group: new("bad")}}},
		)).Error().To(MatchError(ContainSubstring(`"path":["racks"`)))
	})
})
