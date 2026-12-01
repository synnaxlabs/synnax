// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/testutil"
)

// StreamDispatchKeys streams the action channel with the given name until the spec
// ends. The returned function waits for the next action batch on the channel and
// returns its dispatch key.
func StreamDispatchKeys(
	ctx context.Context,
	tx gorp.Tx,
	svc *service.Layer,
	name string,
) func() string {
	ginkgo.GinkgoHelper()
	var ch channel.Channel
	gomega.Expect(svc.Channel.NewRetrieve().
		Where(channel.MatchNames(name)).
		Entry(&ch).
		Exec(ctx, tx)).To(gomega.Succeed())
	streamer := testutil.MustSucceed(svc.Framer.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        channel.Keys{ch.Key()},
		SendOpenAck: true,
	}))
	requests, responses := confluencetestutil.Attach(streamer, 2)
	sCtx, cancel := signal.WithCancel(ctx)
	shutdown := signal.NewHardShutdown(sCtx, cancel)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	ginkgo.DeferCleanup(func() {
		requests.Close()
		confluence.Drain(responses)
		gomega.Expect(shutdown.Close()).To(gomega.Succeed())
	})
	gomega.Eventually(responses.Outlet(), 5*time.Second).Should(gomega.Receive())
	return func() string {
		ginkgo.GinkgoHelper()
		var res framer.StreamerResponse
		gomega.Eventually(responses.Outlet(), 5*time.Second).
			Should(gomega.Receive(&res))
		var scoped struct {
			DispatchKey string `json:"dispatch_key"`
		}
		for sample := range res.Frame.SeriesAt(0).Samples() {
			gomega.Expect(json.Unmarshal(sample, &scoped)).To(gomega.Succeed())
		}
		return scoped.DispatchKey
	}
}
