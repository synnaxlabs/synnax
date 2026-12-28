// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/scale"
	"github.com/synnaxlabs/synnax/pkg/api/scale/pb"
	svcscale "github.com/synnaxlabs/synnax/pkg/service/scale"
	scalepb "github.com/synnaxlabs/synnax/pkg/service/scale/pb"
	grpcscale "github.com/synnaxlabs/synnax/pkg/transport/grpc/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

var pt104 = svcscale.Scale{
	Key:        uuid.New(),
	Name:       "PT-104",
	InputUnit:  "V",
	OutputUnit: "psi",
	Curve: curve.Curve{Variant: curve.MapCurve{
		PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
		Scaled:    spatial.Endpoints{Lower: 0, Upper: 500},
	}},
}

var _ = Describe("Handler", func() {
	BeforeEach(func() {
		transport.ScaleRetrieve.BindHandler(func(
			context.Context,
			scale.RetrieveRequest,
		) (scale.RetrieveResponse, error) {
			return scale.RetrieveResponse{}, nil
		})
	})

	It("Should retrieve scales by key", func(ctx SpecContext) {
		var received scale.RetrieveRequest
		transport.ScaleRetrieve.BindHandler(func(
			_ context.Context,
			req scale.RetrieveRequest,
		) (scale.RetrieveResponse, error) {
			received = req
			return scale.RetrieveResponse{
				Scales: []svcscale.Scale{pt104},
			}, nil
		})
		where := MustSucceed(scalepb.WhereToPB(svcscale.Where{
			Key: &filter.Set[svcscale.Key]{Eq: &pt104.Key},
		}))
		res := MustSucceed(
			grpcscale.NewScaleRetrieveServiceClient(conn).Exec(
				ctx,
				&pb.RetrieveRequest{Where: where},
			),
		)
		Expect(*received.Where.Key.Eq).To(Equal(pt104.Key))
		Expect(scalepb.ScalesFromPB(res.Scales)).To(Equal(
			[]svcscale.Scale{pt104},
		))
	})

	It("Should reject a retrieve whose key is not a UUID", func(ctx SpecContext) {
		Expect(grpcscale.NewScaleRetrieveServiceClient(conn).Exec(
			ctx,
			&pb.RetrieveRequest{Where: &scalepb.Where{
				Key: &scalepb.UuidSet{Eq: new("not-a-uuid")},
			}},
		)).Error().To(MatchError(ContainSubstring("invalid uuid")))
	})
})
