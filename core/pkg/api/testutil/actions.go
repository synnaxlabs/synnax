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
	"bytes"
	"context"
	"encoding/json/jsontext"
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
// ends. The returned function waits for the action batch of the entry with the given
// key and returns its dispatch key. It skips the batches of other entries, as a
// broadcast from an earlier spec can arrive after the stream opens.
func StreamDispatchKeys(
	ctx context.Context,
	tx gorp.Tx,
	svc *service.Layer,
	name string,
) func(key any) string {
	ginkgo.GinkgoHelper()
	var ch channel.Channel
	gomega.Expect(svc.Channel.NewRetrieve().
		Where(channel.MatchHandles(name)).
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
	return func(key any) string {
		ginkgo.GinkgoHelper()
		want := testutil.MustSucceed(json.Marshal(key))
		for {
			var res framer.StreamerResponse
			gomega.Eventually(responses.Outlet(), 5*time.Second).
				Should(gomega.Receive(&res))
			for series := range res.Frame.Series() {
				for sample := range series.Samples() {
					var scoped struct {
						Key         jsontext.Value `json:"key"`
						DispatchKey string         `json:"dispatch_key"`
					}
					gomega.Expect(json.Unmarshal(sample, &scoped)).To(gomega.Succeed())
					if bytes.Equal(scoped.Key, want) {
						return scoped.DispatchKey
					}
				}
			}
		}
	}
}
