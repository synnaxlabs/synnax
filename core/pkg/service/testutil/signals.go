// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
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
	// Group stores the groups of the service under test.
	Group *group.Service
	// Role stores the roles of the service under test.
	Role *role.Service
	// Rack holds the embedded rack, where test records can sit.
	Rack *rack.Service
	// Channel holds the change channels that the Provider declares.
	Channel *channel.Service
	// Calculation stores the calculations of the service under test.
	Calculation *calculation.Service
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
	calcSvc, framerSvc := openFramer(ctx, node, stat, groups, channelSvc)
	provider := testutil.MustSucceed(signals.New(signals.Config{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	roleSvc := testutil.MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB:      node.DB,
		Signals: provider,
	}))
	return &Signals{
		Node:        node,
		Status:      stat,
		Group:       groups,
		Role:        roleSvc,
		Rack:        openRacks(ctx, node, stat, roleSvc),
		Channel:     channelSvc,
		Calculation: calcSvc,
		Framer:      framerSvc,
		Provider:    provider,
	}
}

// openFramer opens the calculation service of node, runs its graph, and opens the
// framer service on both.
func openFramer(
	ctx context.Context,
	node disttestutil.Node,
	stat *status.Service,
	groups *group.Service,
	channels *channel.Service,
) (*calculation.Service, *framer.Service) {
	ginkgo.GinkgoHelper()
	calcSvc := testutil.MustOpen(calculation.OpenService(
		ctx,
		calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channels,
		},
	))
	graph := testutil.MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcSvc,
		Channel:     channels,
		Status:      stat,
		Group:       groups,
	}))
	testutil.StartRun(graph.Run)
	return calcSvc, testutil.MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channels,
		Calculation:  calcSvc,
		ChannelGraph: graph,
	}))
}

// openRacks opens the rack service of node, with a role in roles for its Drivers.
func openRacks(
	ctx context.Context,
	node disttestutil.Node,
	stat *status.Service,
	roles *role.Service,
) *rack.Service {
	ginkgo.GinkgoHelper()
	return testutil.MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  stat,
		DriverRole: testutil.MustSucceed(
			racktestutil.CreateDriverRole(ctx, node.DB, roles),
		),
	}))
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
	return OpenStreamer(ctx, s.Framer, ch.Key())
}

// OpenStreamer streams keys from f until the spec ends. It returns once the streamer is
// open.
func OpenStreamer(
	ctx context.Context,
	f *framer.Service,
	keys ...channel.Key,
) confluence.Outlet[framer.StreamerResponse] {
	ginkgo.GinkgoHelper()
	streamer := testutil.MustSucceed(f.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        keys,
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

// ReceiveSetKey waits for the next frame on the set or action channel that responses
// streams and returns the key of its record.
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

// EntryWriter writes the entries of a service whose writer stamps dispatch keys onto
// its action batches.
type EntryWriter[E, A, W any] interface {
	// Create creates e and sets its key.
	Create(ctx context.Context, e *E) error
	// Delete deletes the entries with the given keys.
	Delete(ctx context.Context, keys ...uuid.UUID) error
	// Apply applies acts to the entry with the given key.
	Apply(ctx context.Context, key uuid.UUID, acts ...A) error
	// WithDispatchKey returns a writer that stamps dispatchKey onto its action batches.
	WithDispatchKey(dispatchKey string) W
}

// Entries holds the parts of a service that the entry signal specs use.
type Entries[E interface{ GorpKey() uuid.UUID }, A any, W EntryWriter[E, A, W]] struct {
	// Signals streams the change channels of the service.
	Signals *Signals
	// Channel prefixes the names of the change channels, as in sy_can_bus.
	Channel string
	// NewWriter opens a writer of the service in tx.
	NewWriter func(tx gorp.Tx) W
	// New returns an entry with no key.
	New func() E
	// SetName returns the action that renames an entry.
	SetName func(name string) A
}

// ItPublishesEntries adds the specs of the set, delete, and action channels of a
// service. noun names one entry in the spec text. entries runs in each spec, after the
// suite setup.
func ItPublishesEntries[E interface{ GorpKey() uuid.UUID }, A any, W EntryWriter[E, A, W]](
	noun string,
	entries func() Entries[E, A, W],
) {
	ginkgo.GinkgoHelper()
	ginkgo.It(
		"Should publish "+noun+" sets and deletes",
		func(ctx ginkgo.SpecContext) { entries().expectSetsAndDeletes(ctx) },
	)
	ginkgo.It(
		"Should publish create and dispatched actions with their dispatch key",
		func(ctx ginkgo.SpecContext) { entries().expectDispatchedActions(ctx) },
	)
}

func (e Entries[E, A, W]) expectSetsAndDeletes(ctx context.Context) {
	ginkgo.GinkgoHelper()
	sets := e.Signals.OpenStreamer(ctx, e.Channel+"_set")
	deletes := e.Signals.OpenStreamer(ctx, e.Channel+"_delete")
	key := e.create(ctx)
	gomega.Expect(ReceiveSetKey(sets)).To(gomega.Equal(key))
	e.delete(ctx, key)
	gomega.Expect(ReceiveDeletedKeys(deletes)).To(gomega.ContainElement(key))
}

func (e Entries[E, A, W]) expectDispatchedActions(ctx context.Context) {
	ginkgo.GinkgoHelper()
	acts := e.Signals.OpenStreamer(ctx, e.Channel+"_action_set")
	key := e.create(ctx)
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) { e.delete(ctx, key) })
	ExpectDispatchedActions(acts, key, func(name string) error {
		return e.Signals.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return e.NewWriter(tx).
				WithDispatchKey("dk-1").
				Apply(ctx, key, e.SetName(name))
		})
	})
}

func (e Entries[E, A, W]) create(ctx context.Context) uuid.UUID {
	ginkgo.GinkgoHelper()
	entry := e.New()
	gomega.Expect(e.Signals.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.NewWriter(tx).Create(ctx, &entry)
	})).To(gomega.Succeed())
	return entry.GorpKey()
}

func (e Entries[E, A, W]) delete(ctx context.Context, key uuid.UUID) {
	ginkgo.GinkgoHelper()
	gomega.Expect(e.Signals.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.NewWriter(tx).Delete(ctx, key)
	})).To(gomega.Succeed())
}
