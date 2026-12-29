// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/api/ethercat/slave/pb"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	svcslave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	slavepb "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	grpcslave "github.com/synnaxlabs/synnax/pkg/transport/grpc/ethercat/slave"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Handler", func() {
	BeforeEach(func() {
		transport.EtherCATSlaveCreate.BindHandler(func(
			context.Context,
			slave.CreateRequest,
		) (slave.CreateResponse, error) {
			return slave.CreateResponse{}, nil
		})
		transport.EtherCATSlaveRetrieve.BindHandler(func(
			context.Context,
			slave.RetrieveRequest,
		) (slave.RetrieveResponse, error) {
			return slave.RetrieveResponse{}, nil
		})
		transport.EtherCATSlaveDispatch.BindHandler(func(
			context.Context,
			slave.DispatchRequest,
		) (slave.DispatchResponse, error) {
			return slave.DispatchResponse{}, nil
		})
		transport.EtherCATSlaveDelete.BindHandler(func(
			context.Context,
			slave.DeleteRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
	})

	It("Should create slaves and return their keys", func(ctx SpecContext) {
		key := uuid.New()
		var received slave.CreateRequest
		transport.EtherCATSlaveCreate.BindHandler(func(
			_ context.Context,
			req slave.CreateRequest,
		) (slave.CreateResponse, error) {
			received = req
			created := req.Slaves
			created[0].Key = key
			return slave.CreateResponse{Slaves: created}, nil
		})
		pbSlave := MustSucceed(slavepb.SlaveToPB(svcslave.Slave{
			Rack:        rack.NewKey(1, 2),
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      uuid.New(),
		}))
		res := MustSucceed(grpcslave.NewEtherCATSlaveCreateServiceClient(conn).Exec(
			ctx,
			&grpcslave.CreateRequest{
				Slaves:        []*slavepb.Slave{pbSlave},
				RenameIfTaken: true,
			},
		))
		Expect(received.RenameIfTaken).To(BeTrue())
		Expect(received.Slaves[0].ProductCode).To(Equal(uint32(0x0C1E3052)))
		Expect(res.Slaves[0].Key).To(Equal(key.String()))
	})

	It("Should retrieve slaves by master", func(ctx SpecContext) {
		var received slave.RetrieveRequest
		transport.EtherCATSlaveRetrieve.BindHandler(func(
			_ context.Context,
			req slave.RetrieveRequest,
		) (slave.RetrieveResponse, error) {
			received = req
			return slave.RetrieveResponse{}, nil
		})
		m := uuid.New()
		where := MustSucceed(slavepb.WhereToPB(svcslave.Where{
			Master: &filter.Set[master.Key]{Eq: &m},
		}))
		MustSucceed(grpcslave.NewEtherCATSlaveRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: where},
		))
		Expect(*received.Where.Master.Eq).To(Equal(m))
	})

	It("Should dispatch actions to a slave", func(ctx SpecContext) {
		key := uuid.New()
		var received slave.DispatchRequest
		transport.EtherCATSlaveDispatch.BindHandler(func(
			_ context.Context,
			req slave.DispatchRequest,
		) (slave.DispatchResponse, error) {
			received = req
			return slave.DispatchResponse{}, nil
		})
		MustSucceed(grpcslave.NewEtherCATSlaveDispatchServiceClient(conn).Exec(
			ctx,
			&grpcslave.DispatchRequest{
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
		Expect(grpcslave.NewEtherCATSlaveDispatchServiceClient(conn).Exec(
			ctx,
			&grpcslave.DispatchRequest{
				Key:     uuid.New().String(),
				Actions: [][]byte{[]byte("{")},
			},
		)).Error().To(MatchError(ContainSubstring(`"path":["actions","0"]`)))
	})

	It("Should delete slaves by key", func(ctx SpecContext) {
		key := uuid.New()
		var received slave.DeleteRequest
		transport.EtherCATSlaveDelete.BindHandler(func(
			_ context.Context,
			req slave.DeleteRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		MustSucceed(grpcslave.NewEtherCATSlaveDeleteServiceClient(conn).Exec(
			ctx,
			&grpcslave.DeleteRequest{Keys: []string{key.String()}},
		))
		Expect(received.Keys).To(Equal([]svcslave.Key{key}))
	})

	It("Should reject a key that is not a UUID", func(ctx SpecContext) {
		Expect(grpcslave.NewEtherCATSlaveDeleteServiceClient(conn).Exec(
			ctx,
			&grpcslave.DeleteRequest{Keys: []string{"not-a-uuid"}},
		)).Error().To(MatchError(ContainSubstring(`"path":["keys"]`)))
	})

	It("Should reject a created slave with an invalid key", func(ctx SpecContext) {
		Expect(grpcslave.NewEtherCATSlaveCreateServiceClient(conn).Exec(
			ctx,
			&grpcslave.CreateRequest{
				Slaves: []*slavepb.Slave{{Key: "not-a-uuid"}},
			},
		)).Error().To(MatchError(ContainSubstring(`"path":["slaves"`)))
	})

	It("Should reject a retrieve with an invalid key", func(ctx SpecContext) {
		Expect(grpcslave.NewEtherCATSlaveRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: &slavepb.Where{
				Key: &slavepb.UuidSet{Eq: new("not-a-uuid")},
			}},
		)).Error().To(MatchError(ContainSubstring("validation")))
	})

	It("Should reject a dispatch with an invalid slave key", func(ctx SpecContext) {
		Expect(grpcslave.NewEtherCATSlaveDispatchServiceClient(conn).Exec(
			ctx,
			&grpcslave.DispatchRequest{Key: "not-a-uuid"},
		)).Error().To(MatchError(ContainSubstring(`"path":["key"]`)))
	})
})
