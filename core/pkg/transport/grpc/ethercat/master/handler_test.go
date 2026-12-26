// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/master/pb"
	svcmaster "github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	masterpb "github.com/synnaxlabs/synnax/pkg/service/ethercat/master/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	grpcmaster "github.com/synnaxlabs/synnax/pkg/transport/grpc/ethercat/master"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Handler", func() {
	BeforeEach(func() {
		transport.EtherCATMasterCreate.BindHandler(func(
			context.Context,
			master.CreateRequest,
		) (master.CreateResponse, error) {
			return master.CreateResponse{}, nil
		})
		transport.EtherCATMasterRetrieve.BindHandler(func(
			context.Context,
			master.RetrieveRequest,
		) (master.RetrieveResponse, error) {
			return master.RetrieveResponse{}, nil
		})
		transport.EtherCATMasterDispatch.BindHandler(func(
			context.Context,
			master.DispatchRequest,
		) (master.DispatchResponse, error) {
			return master.DispatchResponse{}, nil
		})
		transport.EtherCATMasterDelete.BindHandler(func(
			context.Context,
			master.DeleteRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
	})

	It("Should create masters and return their keys", func(ctx SpecContext) {
		key := uuid.New()
		var received master.CreateRequest
		transport.EtherCATMasterCreate.BindHandler(func(
			_ context.Context,
			req master.CreateRequest,
		) (master.CreateResponse, error) {
			received = req
			req.Masters[0].Key = key
			return master.CreateResponse{Masters: req.Masters}, nil
		})
		pbMaster := MustSucceed(masterpb.MasterToPB(svcmaster.Master{
			Rack:      rack.NewKey(1, 2),
			Name:      "Bus",
			Interface: "eth0",
		}))
		res := MustSucceed(grpcmaster.NewEtherCATMasterCreateServiceClient(conn).Exec(
			ctx,
			&grpcmaster.CreateRequest{
				Masters:       []*masterpb.Master{pbMaster},
				RenameIfTaken: true,
			},
		))
		Expect(received.RenameIfTaken).To(BeTrue())
		Expect(received.Masters[0].Interface).To(Equal("eth0"))
		Expect(res.Masters[0].Key).To(Equal(key.String()))
	})

	It("Should retrieve masters by interface", func(ctx SpecContext) {
		var received master.RetrieveRequest
		transport.EtherCATMasterRetrieve.BindHandler(func(
			_ context.Context,
			req master.RetrieveRequest,
		) (master.RetrieveResponse, error) {
			received = req
			return master.RetrieveResponse{}, nil
		})
		where := MustSucceed(masterpb.WhereToPB(svcmaster.Where{
			Interface: &filter.String{Eq: new("eth0")},
		}))
		MustSucceed(grpcmaster.NewEtherCATMasterRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: where},
		))
		Expect(*received.Where.Interface.Eq).To(Equal("eth0"))
	})

	It("Should send the status of a retrieved master", func(ctx SpecContext) {
		key := uuid.New()
		r := rack.NewKey(1, 2)
		transport.EtherCATMasterRetrieve.BindHandler(func(
			context.Context,
			master.RetrieveRequest,
		) (master.RetrieveResponse, error) {
			return master.RetrieveResponse{Masters: []svcmaster.Master{{
				Key:       key,
				Rack:      r,
				Name:      "Bus",
				Interface: "eth0",
				Status: &svcmaster.Status{
					Owner:   new(svcmaster.ResourceID(key)),
					Time:    telem.Now(),
					Variant: status.VariantWarning,
					Message: "Status unknown",
					Details: svcmaster.StatusDetails{Rack: r, Master: key},
				},
			}}}, nil
		})
		res := MustSucceed(grpcmaster.NewEtherCATMasterRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{},
		))
		decoded := MustSucceed(pb.RetrieveResponseFromPB(res))
		Expect(decoded.Masters).To(HaveLen(1))
		st := decoded.Masters[0].Status
		Expect(st).ToNot(BeNil())
		Expect(st.Message).To(Equal("Status unknown"))
		Expect(st.Details).To(Equal(svcmaster.StatusDetails{Rack: r, Master: key}))
	})

	It("Should dispatch actions to a master", func(ctx SpecContext) {
		key := uuid.New()
		var received master.DispatchRequest
		transport.EtherCATMasterDispatch.BindHandler(func(
			_ context.Context,
			req master.DispatchRequest,
		) (master.DispatchResponse, error) {
			received = req
			return master.DispatchResponse{}, nil
		})
		MustSucceed(grpcmaster.NewEtherCATMasterDispatchServiceClient(conn).Exec(
			ctx,
			&grpcmaster.DispatchRequest{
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

	It("Should reject an action that does not decode", func(ctx SpecContext) {
		Expect(grpcmaster.NewEtherCATMasterDispatchServiceClient(conn).Exec(
			ctx,
			&grpcmaster.DispatchRequest{
				Key:     uuid.New().String(),
				Actions: [][]byte{[]byte("{")},
			},
		)).Error().To(MatchError(ContainSubstring(`"path":["actions","0"]`)))
	})

	It("Should delete masters by key", func(ctx SpecContext) {
		key := uuid.New()
		var received master.DeleteRequest
		transport.EtherCATMasterDelete.BindHandler(func(
			_ context.Context,
			req master.DeleteRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcmaster.NewEtherCATMasterDeleteServiceClient(conn).Exec(
			ctx,
			&grpcmaster.DeleteRequest{Keys: []string{key.String()}},
		))
		Expect(received.Keys).To(Equal([]svcmaster.Key{key}))
	})

	It("Should reject a key that is not a UUID", func(ctx SpecContext) {
		Expect(grpcmaster.NewEtherCATMasterDeleteServiceClient(conn).Exec(
			ctx,
			&grpcmaster.DeleteRequest{Keys: []string{"not-a-uuid"}},
		)).Error().To(MatchError(ContainSubstring(`"path":["keys"]`)))
	})

	It("Should reject a created master with an invalid key", func(ctx SpecContext) {
		Expect(grpcmaster.NewEtherCATMasterCreateServiceClient(conn).Exec(
			ctx,
			&grpcmaster.CreateRequest{
				Masters: []*masterpb.Master{{Key: "not-a-uuid"}},
			},
		)).Error().To(MatchError(ContainSubstring(`"path":["masters"`)))
	})

	It("Should reject a retrieve with an invalid key", func(ctx SpecContext) {
		Expect(grpcmaster.NewEtherCATMasterRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: &masterpb.Where{
				Key: &masterpb.UuidSet{Eq: new("not-a-uuid")},
			}},
		)).Error().To(MatchError(ContainSubstring("validation")))
	})

	It("Should reject a dispatch with an invalid master key", func(ctx SpecContext) {
		Expect(grpcmaster.NewEtherCATMasterDispatchServiceClient(conn).Exec(
			ctx,
			&grpcmaster.DispatchRequest{Key: "not-a-uuid"},
		)).Error().To(MatchError(ContainSubstring(`"path":["key"]`)))
	})
})
