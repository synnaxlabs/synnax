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
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"google.golang.org/protobuf/types/known/emptypb"
)

type (
	server = grpc.UnaryServer[
		struct{},
		*emptypb.Empty,
		connectivity.CheckResponse,
		*CheckResponse,
	]
)

type responseTranslator struct{}

var _ grpc.Translator[connectivity.CheckResponse, *CheckResponse] = (*responseTranslator)(
	nil,
)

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
	}, nil
}

func (responseTranslator) Backward(
	_ context.Context,
	r *CheckResponse,
) (connectivity.CheckResponse, error) {
	routes := make([]bind.Route, len(r.ReplayableRoutes))
	for i, rt := range r.ReplayableRoutes {
		routes[i] = bind.Route{Path: rt.Path, Keyed: rt.Keyed}
	}
	return connectivity.CheckResponse{
		ClusterInfo: auth.ClusterInfo{
			ClusterKey:  r.ClusterKey,
			NodeVersion: r.NodeVersion,
			NodeTime:    telem.TimeStamp(r.NodeTime),
		},
		ReplayableRoutes: routes,
	}, nil
}

func New(t *api.Transport, errs *errors.Codec) grpc.BindableTransport {
	s := &server{
		RequestTranslator:  grpc.EmptyTranslator{},
		ResponseTranslator: responseTranslator{},
		ServiceDesc:        &ConnectivityService_ServiceDesc,
		Errors:             errs,
	}
	t.ConnectivityCheck = s
	return s
}
