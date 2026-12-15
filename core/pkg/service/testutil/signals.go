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
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	telemtestutil "github.com/synnaxlabs/x/telem/testutil"
	"github.com/synnaxlabs/x/testutil"
)

// Signals is a node with the services that a test of the change channels of one service
// needs. Open the service under test with Provider, then call Run.
type Signals struct {
	// Node holds the database and the distribution layer of the services.
	Node disttestutil.Node
	// Status stores the statuses of the service under test.
	Status *status.Service
	// Rack holds the embedded rack, where test records can sit.
	Rack *rack.Service
	// Channel holds the change channels that the Provider declares.
	Channel *channel.Service
	// Framer streams the change channels.
	Framer *framer.Service
	// Provider publishes the changes of the service under test. It writes nothing until
	// Run.
	Provider *signals.Provider
}

// OpenSignals opens a node and the services of Signals on it. The Provider writes
// nothing until Run.
func OpenSignals(ctx context.Context) *Signals {
	ginkgo.GinkgoHelper()
	node := disttestutil.NewNode(ctx)
	groups := testutil.MustOpen(group.OpenService(
		ctx,
		group.ServiceConfig{DB: node.DB, NameRules: channeltestutil.NameRules()},
	))
	testutil.MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
	stat := testutil.MustOpen(
		status.OpenService(ctx, status.ServiceConfig{DB: node.DB}),
	)
	roleSvc := testutil.MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: node.DB}))
	rackSvc := testutil.MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  stat,
		DriverRole: testutil.MustSucceed(
			racktestutil.CreateDriverRole(ctx, node.DB, roleSvc),
		),
	}))
	channelSvc := testutil.MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  stat,
		Group:   groups,
	}))
	testutil.StartRun(channelSvc.Run)
	calcSvc := testutil.MustOpen(calculation.OpenService(
		ctx,
		calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		},
	))
	graph := testutil.MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      stat,
		Group:       groups,
	}))
	framerSvc := testutil.MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: graph,
	}))
	provider := testutil.MustSucceed(signals.New(signals.Config{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	return &Signals{
		Node:     node,
		Status:   stat,
		Rack:     rackSvc,
		Channel:  channelSvc,
		Framer:   framerSvc,
		Provider: provider,
	}
}

// Run starts the Provider and returns once it writes.
func (s *Signals) Run() {
	ginkgo.GinkgoHelper()
	testutil.StartRun(s.Provider.Run)
	gomega.Eventually(s.Provider.Ready()).Should(gomega.BeClosed())
}

// OpenStreamer streams the channel with the given name until the spec ends. It returns
// once the streamer is open.
func (s *Signals) OpenStreamer(
	ctx context.Context,
	name string,
) confluence.Outlet[framer.StreamerResponse] {
	ginkgo.GinkgoHelper()
	var ch channel.Channel
	gomega.Expect(s.Channel.NewRetrieve().
		Where(channel.MatchNames(name)).
		Entry(&ch).
		Exec(ctx, s.Node.DB)).To(gomega.Succeed())
	streamer := testutil.MustSucceed(s.Framer.NewStreamer(ctx, framer.StreamerConfig{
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
	return responses
}

// ReceiveJSON waits for the next frame on responses and decodes each of its samples
// into a T. A later sample overwrites the fields that an earlier one set.
func ReceiveJSON[T any](responses confluence.Outlet[framer.StreamerResponse]) T {
	ginkgo.GinkgoHelper()
	var res framer.StreamerResponse
	gomega.Eventually(responses.Outlet(), 5*time.Second).Should(gomega.Receive(&res))
	var v T
	for sample := range telemtestutil.SeriesAt(res.Frame, 0).Samples() {
		gomega.Expect(json.Unmarshal(sample, &v)).To(gomega.Succeed())
	}
	return v
}

// ReceiveSetKey waits for the next frame on the set channel that responses streams and
// returns the key of the record it sets.
func ReceiveSetKey(responses confluence.Outlet[framer.StreamerResponse]) uuid.UUID {
	ginkgo.GinkgoHelper()
	return ReceiveJSON[struct {
		Key uuid.UUID `json:"key"`
	}](responses).Key
}

// ReceiveDeletedKeys waits for the next frame on the delete channel that responses
// streams and returns the keys it deletes.
func ReceiveDeletedKeys(
	responses confluence.Outlet[framer.StreamerResponse],
) []uuid.UUID {
	ginkgo.GinkgoHelper()
	var res framer.StreamerResponse
	gomega.Eventually(responses.Outlet(), 5*time.Second).Should(gomega.Receive(&res))
	var keys []uuid.UUID
	for sample := range telemtestutil.SeriesAt(res.Frame, 0).Samples() {
		keys = append(keys, uuid.UUID(sample))
	}
	return keys
}

// ExpectDispatchedActions expects acts, an action channel, to carry the create of the
// entry with key, nothing for a rename to an empty name, and the batch of a valid
// rename with the dispatch key dk-1. rename sets the name of the entry with the
// dispatch key dk-1.
func ExpectDispatchedActions(
	acts confluence.Outlet[framer.StreamerResponse],
	key uuid.UUID,
	rename func(name string) error,
) {
	ginkgo.GinkgoHelper()
	type batch struct {
		Key         uuid.UUID `json:"key"`
		DispatchKey string    `json:"dispatch_key"`
		Actions     []struct {
			Type string `json:"type"`
		} `json:"actions"`
	}
	created := ReceiveJSON[batch](acts)
	gomega.Expect(created.Key).To(gomega.Equal(key))
	gomega.Expect(created.Actions).To(gomega.HaveLen(1))
	gomega.Expect(created.Actions[0].Type).To(gomega.Equal("create"))
	gomega.Expect(rename("")).To(gomega.MatchError(gomega.ContainSubstring("name")))
	gomega.Consistently(acts.Outlet(), 500*time.Millisecond).
		ShouldNot(gomega.Receive())
	gomega.Expect(rename("Renamed")).To(gomega.Succeed())
	applied := ReceiveJSON[batch](acts)
	gomega.Expect(applied.Key).To(gomega.Equal(key))
	gomega.Expect(applied.DispatchKey).To(gomega.Equal("dk-1"))
}
