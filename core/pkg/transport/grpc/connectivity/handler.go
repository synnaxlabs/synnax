// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package connectivity serves the connectivity check route over gRPC. Clients call it
// to confirm that they can reach the Core.
package connectivity

import (
	"context"

	"github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/x/errors"
)

type (
	server = grpc.UnaryServer[
		connectivity.CheckRequest,
		*CheckRequest,
		connectivity.CheckResponse,
		*CheckResponse,
	]
)

type (
	requestTranslator  struct{}
	responseTranslator struct{}
)

var (
	_ grpc.BackwardTranslator[connectivity.CheckRequest, *CheckRequest]  = requestTranslator{}
	_ grpc.ForwardTranslator[connectivity.CheckResponse, *CheckResponse] = responseTranslator{}
)

func (requestTranslator) Backward(
	_ context.Context,
	r *CheckRequest,
) (connectivity.CheckRequest, error) {
	return connectivity.CheckRequest{ReplayableHash: r.ReplayableHash}, nil
}

func (responseTranslator) Forward(
	_ context.Context,
	r connectivity.CheckResponse,
) (*CheckResponse, error) {
	routes := make([]*Route, len(r.ReplayableRoutes))
	for i, rt := range r.ReplayableRoutes {
		routes[i] = &Route{Path: rt.Path, Keyed: rt.Keyed}
	}
	return &CheckResponse{
		ClusterKey:       r.ClusterKey,
		NodeVersion:      r.NodeVersion,
		NodeTime:         int64(r.NodeTime),
		ReplayableRoutes: routes,
		ReplayableHash:   r.ReplayableHash,
	}, nil
}

var _ grpc.SmallMessage = (*CheckRequest)(nil)

// MessageSizeLimit implements grpc.SmallMessage. A check holds one hash, and the Core
// reads it with no session.
func (*CheckRequest) MessageSizeLimit() int { return 64 << 10 }

func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	s := &server{
		RequestTranslator:  requestTranslator{},
		ResponseTranslator: responseTranslator{},
		ServiceDesc:        &ConnectivityService_ServiceDesc,
		Errors:             errs,
	}
	t.ConnectivityCheck = s
	return s
}
