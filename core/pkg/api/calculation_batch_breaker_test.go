// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation batch breaker", func() {
	virtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	It(
		"Should not stream an edit of a dispatch that names a channel the subject "+
			"cannot read when a later edit of the dispatch undoes it",
		func(ctx SpecContext) {
			visible, secret := virtual(ctx), virtual(ctx)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", visible.Handle),
			}
			var output channel.Channel
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				created, err := svc.Calculation.NewWriter(tx).
					CreateOutput(ctx, &c, channel.Channel{Handle: UniqueChannelName()})
				if err == nil {
					output = created[0]
				}
				return err
			})).To(Succeed())
			var actions channel.Channel
			Expect(svc.Channel.NewRetrieve().
				Where(channel.MatchHandles("sy_calculation_action_set")).
				Entry(&actions).
				Exec(ctx, db)).To(Succeed())
			viewer := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				user.User{Name: "viewer-" + uuid.New().String()},
			))
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				viewer.Key,
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeCalculation},
				channel.ResourceID(visible.Key()),
				channel.ResourceID(output.Key()),
				framer.ResourceIDs(channel.Keys{actions.Key()})[0],
			))
			// The suite opens the layer without running it, and only a running
			// signals writer writes the action set.
			StartRun(svc.Signals.Run)
			client, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() {
				done <- apiLayer.Framer.Stream(AuthedCtx(ctx, viewer), server)
			}()
			DeferCleanup(func() {
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
			})
			Expect(client.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{actions.Key()},
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
			setExpression := func(format, name string) calculation.Action {
				return calculation.NewSetExpressionAction(
					calculation.SetExpressionPayload{
						Expression: fmt.Sprintf(format, name),
					},
				)
			}
			dispatch := func(acts ...calculation.Action) {
				GinkgoHelper()
				Expect(post(
					rootToken,
					"/api/v1/calculation/dispatch",
					apicalculation.DispatchRequest{Key: c.Key, Actions: acts},
					nil,
				)).To(Succeed())
			}
			dispatch(
				setExpression("return %s * 2", secret.Handle),
				setExpression("return %s * 3", visible.Handle),
			)
			// The viewer reads the next edit, so it marks the end of what to check.
			marker := fmt.Sprintf("return %s * 4", visible.Handle)
			dispatch(setExpression("return %s * 4", visible.Handle))
			var received []string
			for !slices.ContainsFunc(received, func(s string) bool {
				return strings.Contains(s, marker)
			}) {
				res := MustSucceed(client.Receive())
				for _, series := range res.Frame.Get(actions.Key()).Series {
					for sample := range series.Samples() {
						received = append(received, string(sample))
					}
				}
			}
			for _, s := range received {
				Expect(s).ToNot(ContainSubstring(secret.Handle))
			}
		},
		SpecTimeout(30*time.Second),
	)
})
