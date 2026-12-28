// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package scale serves the scale retrieve route over gRPC. It translates
// requests and responses between protobuf and API types.
package scale

import (
	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/scale"
	"github.com/synnaxlabs/synnax/pkg/api/scale/pb"
	"github.com/synnaxlabs/x/errors"
)

type retrieveServer = grpc.UnaryServer[
	scale.RetrieveRequest,
	*pb.RetrieveRequest,
	scale.RetrieveResponse,
	*pb.RetrieveResponse,
]

// New binds the scale retrieve route to t and returns its gRPC transport.
func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	retrieve := &retrieveServer{
		RequestTranslator: grpc.BackwardFunc[scale.RetrieveRequest, *pb.RetrieveRequest](
			pb.RetrieveRequestFromPB,
		),
		ResponseTranslator: grpc.ForwardFunc[scale.RetrieveResponse, *pb.RetrieveResponse](
			pb.RetrieveResponseToPB,
		),
		ServiceDesc: &ScaleRetrieveService_ServiceDesc,
		Errors:      errs,
	}
	t.ScaleRetrieve = retrieve
	return retrieve
}
