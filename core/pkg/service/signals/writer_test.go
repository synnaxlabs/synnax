// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Run", func() {
	var (
		sigs    *signals.Provider
		state   *actions.State[uuid.UUID, action]
		setName string
		actName string
	)
	BeforeEach(func(ctx SpecContext) {
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		state = actions.NewState[uuid.UUID, action](db)
		setName, actName = nextName(), nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			SetName:    setName,
			DeleteName: nextName(),
		})).To(Succeed())
		Expect(sigs.PublishActions(ctx, signals.ActionConfig[uuid.UUID, action]{
			Name:     actName,
			Actions:  state,
			Resource: testResource[uuid.UUID],
		})).To(Succeed())
	})

	createWithAction := func(ctx SpecContext, name string) testUUIDEntry {
		GinkgoHelper()
		e := testUUIDEntry{Key: uuid.New(), Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := uuidTable.NewCreate().Entry(&e).Exec(ctx, tx); err != nil {
				return err
			}
			state.Dispatcher().Attach(tx, e.Key, action{Type: "create"})
			return nil
		})).To(Succeed())
		return e
	}

	It("Should write the changes of one commit as one frame", func(ctx SpecContext) {
		StartRun(sigs.Run)
		set, act := retrieveChannel(ctx, setName), retrieveChannel(ctx, actName)
		responses := openStreamer(ctx, set.Key(), act.Key())
		e := createWithAction(ctx, "whole")
		var res framer.StreamerResponse
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		Expect(res.Frame.KeysSlice()).To(ConsistOf(set.Key(), act.Key()))
		Expect(decodeBatches(res.Frame.Get(act.Key()).Series[0])).
			To(ConsistOf(HaveField("Key", e.Key)))
	})

	It("Should be ready once Run opens its writer", func(ctx SpecContext) {
		responses := openStreamer(ctx, retrieveChannel(ctx, setName).Key())
		Expect(sigs.Ready()).ToNot(BeClosed())
		StartRun(sigs.Run)
		Eventually(sigs.Ready()).Should(BeClosed())
		createWithAction(ctx, "ready")
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())
	})

	It("Should be ready once Run returns an error", func(ctx SpecContext) {
		Expect(sigs.Close()).To(Succeed())
		Expect(sigs.Run(ctx)).To(MatchError(ContainSubstring("after close")))
		Expect(sigs.Ready()).To(BeClosed())
	})

	It("Should write nothing for a commit before Run", func(ctx SpecContext) {
		set := retrieveChannel(ctx, setName)
		responses := openStreamer(ctx, set.Key())
		createWithAction(ctx, "before")
		StartRun(sigs.Run)
		createWithAction(ctx, "after")
		Expect(receiveSamples(responses)).To(ConsistOf(
			WithTransform(func(b []byte) string { return string(b) },
				ContainSubstring(`"name":"after"`)),
		))
	})

	It("Should write nothing after Run returns", func(ctx SpecContext) {
		stop := StartRun(sigs.Run)
		responses := openStreamer(ctx, retrieveChannel(ctx, setName).Key())
		stop()
		createWithAction(ctx, "closed")
		Consistently(responses.Outlet(), 250*time.Millisecond).ShouldNot(Receive())
	})

	It("Should fail to publish a channel after Run starts", func(ctx SpecContext) {
		StartRun(sigs.Run)
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			DeleteName: nextName(),
		})).To(MatchError(ContainSubstring("after Run")))
	})

	It("Should return an error when called twice", func(ctx SpecContext) {
		StartRun(sigs.Run)
		Expect(sigs.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	It("Should write the frames it holds and return on Close", func(ctx SpecContext) {
		errs := make(chan error, 1)
		go func() { errs <- sigs.Run(ctx) }()
		set := retrieveChannel(ctx, setName)
		responses := openStreamer(ctx, set.Key())
		Eventually(func() bool {
			createWithAction(ctx, "closing")
			select {
			case <-responses.Outlet():
				return true
			case <-time.After(10 * time.Millisecond):
				return false
			}
		}).Should(BeTrue())
		createWithAction(ctx, "last")
		Expect(sigs.Close()).To(Succeed())
		Eventually(errs).Should(Receive(BeNil()))
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Expect(responses.Outlet()).To(Receive(&res))
			var samples []string
			for s := range SeriesAt(res.Frame, 0).Samples() {
				samples = append(samples, string(s))
			}
			g.Expect(samples).To(ContainElement(ContainSubstring(`"name":"last"`)))
		}, 5*time.Second).Should(Succeed())
	})

	It("Should return an error when called after Close", func(ctx SpecContext) {
		Expect(sigs.Close()).To(Succeed())
		Expect(sigs.Run(ctx)).To(MatchError(ContainSubstring("run called after close")))
	})

	It("Should return the error of a writer that fails to open", func(ctx SpecContext) {
		key := retrieveChannel(ctx, setName).Key()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, key, true)
		})).To(Succeed())
		Expect(sigs.Run(ctx)).To(MatchError(query.ErrNotFound))
		Expect(sigs.Ready()).To(BeClosed())
	})

	It("Should return nil without change channels", func(ctx SpecContext) {
		empty := MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		runCtx, cancel := context.WithCancelCause(ctx)
		cancel(errors.New("stopped by spec"))
		Expect(empty.Run(runCtx)).To(Succeed())
		Expect(empty.Ready()).To(BeClosed())
	})
})
