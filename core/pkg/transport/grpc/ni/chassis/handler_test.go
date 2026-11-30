// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/api/ni/chassis/pb"
	svcchassis "github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	chassispb "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	grpcchassis "github.com/synnaxlabs/synnax/pkg/transport/grpc/ni/chassis"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Handler", func() {
	BeforeEach(func() {
		transport.NIChassisCreate.BindHandler(func(
			context.Context,
			chassis.CreateRequest,
		) (chassis.CreateResponse, error) {
			return chassis.CreateResponse{}, nil
		})
		transport.NIChassisUpdate.BindHandler(func(
			context.Context,
			chassis.UpdateRequest,
		) (chassis.UpdateResponse, error) {
			return chassis.UpdateResponse{}, nil
		})
		transport.NIChassisDelete.BindHandler(func(
			context.Context,
			chassis.DeleteRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
	})

	It("Should create chassis and return their keys", func(ctx SpecContext) {
		key := uuid.New()
		var received chassis.CreateRequest
		transport.NIChassisCreate.BindHandler(func(
			_ context.Context,
			req chassis.CreateRequest,
		) (chassis.CreateResponse, error) {
			received = req
			req.Chassis[0].Key = key
			return chassis.CreateResponse{Chassis: req.Chassis}, nil
		})
		pbChassis := MustSucceed(chassispb.ChassisToPB(svcchassis.Chassis{
			Rack:         rack.NewKey(1, 2),
			Name:         "cDAQ-9189",
			ResourceName: "{GUID}",
			Model:        "cDAQ-9189",
		}))
		res := MustSucceed(grpcchassis.NewNIChassisCreateServiceClient(conn).Exec(
			ctx,
			&grpcchassis.CreateRequest{Chassis: []*chassispb.Chassis{pbChassis}},
		))
		Expect(received.Chassis[0].ResourceName).To(Equal("{GUID}"))
		Expect(res.Chassis[0].Key).To(Equal(key.String()))
	})

	It("Should retrieve chassis by serial", func(ctx SpecContext) {
		var received chassis.RetrieveRequest
		transport.NIChassisRetrieve.BindHandler(func(
			_ context.Context,
			req chassis.RetrieveRequest,
		) (chassis.RetrieveResponse, error) {
			received = req
			return chassis.RetrieveResponse{}, nil
		})
		where := MustSucceed(chassispb.WhereToPB(svcchassis.Where{
			Serial: &filter.String{Eq: new("01A")},
		}))
		MustSucceed(grpcchassis.NewNIChassisRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: where},
		))
		Expect(*received.Where.Serial.Eq).To(Equal("01A"))
	})

	It("Should update the configuration group of a chassis", func(ctx SpecContext) {
		key := uuid.New()
		var received chassis.UpdateRequest
		transport.NIChassisUpdate.BindHandler(func(
			_ context.Context,
			req chassis.UpdateRequest,
		) (chassis.UpdateResponse, error) {
			received = req
			return chassis.UpdateResponse{Chassis: svcchassis.Chassis{
				Key:          req.Key,
				Rack:         rack.NewKey(1, 2),
				Name:         "Stored",
				ResourceName: "{GUID}",
				Model:        "NI 9205",
			}}, nil
		})
		update := svcchassis.Update{Variant: svcchassis.ConfigurationUpdate{
			Configuration: svcchassis.Configuration{Name: "Bench chassis"},
		}}
		res := MustSucceed(grpcchassis.NewNIChassisUpdateServiceClient(conn).Exec(
			ctx,
			&grpcchassis.UpdateRequest{
				Key:    key.String(),
				Update: MustSucceed(chassispb.UpdateToPB(update)),
			},
		))
		Expect(received.Key).To(Equal(key))
		Expect(received.Update).To(Equal(update))
		Expect(res.Chassis.Key).To(Equal(key.String()))
		Expect(res.Chassis.Name).To(Equal("Stored"))
	})

	It("Should dispatch actions to a chassis", func(ctx SpecContext) {
		key := uuid.New()
		var received chassis.DispatchRequest
		transport.NIChassisDispatch.BindHandler(func(
			_ context.Context,
			req chassis.DispatchRequest,
		) (chassis.DispatchResponse, error) {
			received = req
			return chassis.DispatchResponse{}, nil
		})
		MustSucceed(grpcchassis.NewNIChassisDispatchServiceClient(conn).Exec(
			ctx,
			&grpcchassis.DispatchRequest{
				Key:         key.String(),
				DispatchKey: "dk",
				Actions: [][]byte{
					[]byte(`{"type":"set","set":{"path":["name"],"value":"Bench"}}`),
				},
			},
		))
		Expect(received.Key).To(Equal(key))
		Expect(received.DispatchKey).To(Equal("dk"))
		Expect(received.Actions).To(HaveLen(1))
		Expect(received.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})

	// The server refuses a route with no handler before it decodes the request.
	bindUnreachableDispatch := func() {
		transport.NIChassisDispatch.BindHandler(func(
			context.Context,
			chassis.DispatchRequest,
		) (chassis.DispatchResponse, error) {
			Fail("the handler received a request that should not decode")
			return chassis.DispatchResponse{}, nil
		})
	}

	It("Should reject a dispatch whose key is not a UUID", func(ctx SpecContext) {
		bindUnreachableDispatch()
		Expect(grpcchassis.NewNIChassisDispatchServiceClient(conn).Exec(
			ctx,
			&grpcchassis.DispatchRequest{Key: "not-a-key"},
		)).Error().To(MatchError(ContainSubstring(`"path":["key"]`)))
	})

	It("Should reject a dispatch with an action that does not decode", func(
		ctx SpecContext,
	) {
		bindUnreachableDispatch()
		Expect(grpcchassis.NewNIChassisDispatchServiceClient(conn).Exec(
			ctx,
			&grpcchassis.DispatchRequest{
				Key:     uuid.New().String(),
				Actions: [][]byte{[]byte("{")},
			},
		)).Error().To(MatchError(ContainSubstring(`"path":["actions","0"]`)))
	})

	It("Should delete chassis by key", func(ctx SpecContext) {
		key := uuid.New()
		var received chassis.DeleteRequest
		transport.NIChassisDelete.BindHandler(func(
			_ context.Context,
			req chassis.DeleteRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcchassis.NewNIChassisDeleteServiceClient(conn).Exec(
			ctx,
			&grpcchassis.DeleteRequest{Keys: []string{key.String()}},
		))
		Expect(received.Keys).To(Equal([]svcchassis.Key{key}))
	})

	It("Should reject a key that is not a UUID", func(ctx SpecContext) {
		Expect(grpcchassis.NewNIChassisDeleteServiceClient(conn).Exec(
			ctx,
			&grpcchassis.DeleteRequest{Keys: []string{"not-a-uuid"}},
		)).Error().To(MatchError(ContainSubstring("invalid uuid")))
	})

	It("Should reject a created chassis with an invalid key", func(ctx SpecContext) {
		Expect(grpcchassis.NewNIChassisCreateServiceClient(conn).Exec(
			ctx,
			&grpcchassis.CreateRequest{
				Chassis: []*chassispb.Chassis{{Key: "not-a-uuid"}},
			},
		)).Error().To(MatchError(ContainSubstring("invalid uuid")))
	})

	It(
		"Should reject a created chassis whose status variant is unknown",
		func(ctx SpecContext) {
			transport.NIChassisCreate.BindHandler(func(
				_ context.Context,
				req chassis.CreateRequest,
			) (chassis.CreateResponse, error) {
				req.Chassis[0].Status = &svcchassis.Status{Variant: "bogus"}
				return chassis.CreateResponse{Chassis: req.Chassis}, nil
			})
			pbChassis := MustSucceed(chassispb.ChassisToPB(svcchassis.Chassis{
				Key: uuid.New(),
			}))
			Expect(grpcchassis.NewNIChassisCreateServiceClient(conn).Exec(
				ctx,
				&grpcchassis.CreateRequest{Chassis: []*chassispb.Chassis{pbChassis}},
			)).Error().To(MatchError(ContainSubstring("unrecognized status.Variant")))
		},
	)

	It("Should reject an update with an invalid chassis key", func(ctx SpecContext) {
		Expect(grpcchassis.NewNIChassisUpdateServiceClient(conn).Exec(
			ctx,
			&grpcchassis.UpdateRequest{Key: "not-a-uuid"},
		)).Error().To(MatchError(ContainSubstring("invalid uuid")))
	})
})
