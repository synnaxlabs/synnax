// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"context"
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	setChannelName    = "sy_panel_set"
	deleteChannelName = "sy_panel_delete"
)

var _ = Describe("Signals", func() {
	openStreamer := func(ctx context.Context, name string) confluence.Outlet[framer.StreamerResponse] {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channelSvc.NewRetrieve().Where(channel.MatchHandles(name)).Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{ch.Key()},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.Isolated()
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), time.Second*5).Should(Receive())
		return responses
	}

	It("Should create the set and delete signal channels", func(ctx SpecContext) {
		for _, name := range []string{setChannelName, deleteChannelName} {
			var ch channel.Channel
			Expect(
				channelSvc.NewRetrieve().Where(channel.MatchHandles(name)).Entry(&ch).
					Exec(ctx, db),
			).To(Succeed())
			Expect(ch.Virtual).To(BeTrue())
			Expect(channelSvc.IsBuiltin(ch.Key())).To(BeTrue())
		}
	})

	It(
		"Should broadcast a dispatched action vector on the set channel",
		func(ctx SpecContext) {
			responses := openStreamer(ctx, setChannelName)
			p := panel.Panel{Name: "sig", Project: &proj.Key}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &p)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, p.Key)
				})).To(Succeed())
			})
			Expect(dispatch(ctx, p.Key, "dk-1", []panel.Action{
				panel.NewSetAction(
					panel.SetPayload{Path: []string{"name"}, Value: "renamed"},
				),
			})).To(Succeed())
			var decoded []actions.Scoped[panel.Key, panel.Action]
			for len(decoded) < 3 {
				var res framer.StreamerResponse
				Eventually(responses.Outlet(), time.Second*5).Should(Receive(&res))
				for sample := range SeriesAt(res.Frame, 0).Samples() {
					var sa actions.Scoped[panel.Key, panel.Action]
					Expect(json.Unmarshal(sample, &sa)).To(Succeed())
					decoded = append(decoded, sa)
				}
			}
			created := decoded[0]
			Expect(created.Key).To(Equal(p.Key))
			Expect(created.DispatchKey).To(BeEmpty())
			Expect(created.Actions).To(HaveLen(1))
			Expect(created.Actions[0].Type).To(Equal(panel.ActionTypeCreate))
			Expect(created.Actions[0].Create.Panel.Key).To(Equal(p.Key))
			renamed := decoded[1]
			Expect(renamed.Key).To(Equal(p.Key))
			Expect(renamed.DispatchKey).To(Equal("dk-1"))
			Expect(renamed.Actions).To(HaveLen(1))
			Expect(renamed.Actions[0].Type).To(Equal(panel.ActionTypeSet))
			followed := decoded[2]
			Expect(followed.Key).To(Equal(p.Key))
			Expect(followed.DispatchKey).To(BeEmpty())
			Expect(followed.Actions).To(HaveLen(1))
			Expect(followed.Actions[0].Set.Path).To(Equal([]string{"handle"}))
			Expect(followed.Actions[0].Set.Value).To(Equal("renamed"))
		},
	)

	It(
		"Should not broadcast a create rejected by a reference check",
		func(ctx SpecContext) {
			responses := openStreamer(ctx, setChannelName)
			missing := uuid.New()
			p := panel.Panel{Name: "sig-reject", Project: &missing}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &p)
			})).To(MatchError(ContainSubstring("does not exist")))
			Consistently(responses.Outlet(), 250*time.Millisecond).ShouldNot(Receive())
		},
	)

	It(
		"Should emit the deleted panel key on the delete channel",
		func(ctx SpecContext) {
			responses := openStreamer(ctx, deleteChannelName)
			p := panel.Panel{Name: "sig-del", Project: &proj.Key}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &p)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, p.Key)
			})).To(Succeed())
			var res framer.StreamerResponse
			Eventually(responses.Outlet(), time.Second*5).Should(Receive(&res))
			var keys []uuid.UUID
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				keys = append(keys, uuid.UUID(sample))
			}
			Expect(keys).To(ContainElement(p.Key))
		},
	)
})
