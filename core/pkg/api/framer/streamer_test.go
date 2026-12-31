// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/x/testutil"
)

// streamerClient is the client end of a stream of frames.
type streamerClient = freighter.ClientStream[
	apiframer.StreamerRequest,
	apiframer.StreamerResponse,
]

// serveStream opens a stream of req as the subject of ctx, on a test stream with
// buffers, and waits for its ack. The channel gets the error that the stream ends with.
func serveStream(
	ctx freighter.Context,
	req apiframer.StreamerRequest,
	buffers ...int,
) (streamerClient, <-chan error) {
	GinkgoHelper()
	client, server := freightertestutil.NewStreams[
		apiframer.StreamerRequest,
		apiframer.StreamerResponse,
	](ctx, buffers...)
	done := make(chan error, 1)
	go func() { done <- apiSvc.Stream(ctx, server) }()
	Expect(client.Send(ctx, req)).To(Succeed())
	Expect(MustSucceed(client.Receive(ctx)).Frame.Empty()).To(BeTrue())
	return client, done
}

// openStream opens a stream as serveStream does and closes it after the spec.
func openStream(ctx freighter.Context, req apiframer.StreamerRequest) streamerClient {
	GinkgoHelper()
	client, done := serveStream(ctx, req)
	DeferCleanup(func() {
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
	})
	return client
}

// receiveSamples returns the samples of ch in the next frame that client receives.
func receiveSamples(
	ctx context.Context,
	client streamerClient,
	ch channel.Key,
) [][]byte {
	GinkgoHelper()
	var out [][]byte
	for _, series := range MustSucceed(client.Receive(ctx)).Frame.Get(ch).Series {
		for sample := range series.Samples() {
			out = append(out, sample)
		}
	}
	return out
}
