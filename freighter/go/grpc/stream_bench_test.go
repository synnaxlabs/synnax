// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"context"
	"testing"

	"github.com/synnaxlabs/freighter"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/freighter/testutil"
	"google.golang.org/grpc/metadata"
)

// discardStream is the gRPC side of a server stream. It accepts each response at once.
type discardStream struct{ ctx context.Context }

func (s discardStream) Context() context.Context   { return s.ctx }
func (discardStream) Send(*v1.Response) error      { return nil }
func (discardStream) Recv() (*v1.Request, error)   { return &v1.Request{}, nil }
func (discardStream) RecvMsg(any) error            { return nil }
func (discardStream) SetHeader(metadata.MD) error  { return nil }
func (discardStream) SendHeader(metadata.MD) error { return nil }
func (discardStream) SetTrailer(metadata.MD)       {}

// BenchmarkStreamSend measures the cost that a server stream adds to one gRPC send.
func BenchmarkStreamSend(b *testing.B) {
	server := newStreamServer()
	server.BindHandler(func(
		ctx context.Context,
		stream freighter.ServerStream[testutil.Request, testutil.Response],
	) error {
		b.ReportAllocs()
		for b.Loop() {
			if err := stream.Send(ctx, testutil.Response{ID: 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err := server.Handler(b.Context(), discardStream{ctx: b.Context()}); err != nil {
		b.Fatal(err)
	}
}
