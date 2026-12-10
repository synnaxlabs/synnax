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

var _ = Describe("Calculation batch breaker", Ordered, ContinueOnFailure, func() {
	// The suite opens the layer without running it, only a running signals writer
	// writes the action set, and the signals writer runs once per layer.
	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		StartRun(svc.Signals.Run)
	})

	virtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	type watched struct {
		calculation             calculation.Calculation
		output, visible, secret channel.Channel
		// receive returns the action set samples of the next frame that the viewer
		// receives.
		receive func() []string
	}

	// watch creates a calculation of visible and streams its action set to a viewer
	// that can read the calculation and visible, but not secret.
	watch := func(ctx SpecContext) watched {
		GinkgoHelper()
		w := watched{visible: virtual(ctx), secret: virtual(ctx)}
		w.calculation.Expression = fmt.Sprintf("return %s * 2", w.visible.Name)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			created, err := svc.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&w.calculation,
				channel.Channel{Name: UniqueChannelName()},
			)
			if err == nil {
				w.output = created[0]
			}
			return err
		})).To(Succeed())
		var actions channel.Channel
		Expect(svc.Channel.NewRetrieve().
			Where(channel.MatchNames("sy_calculation_action_set")).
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
			channel.ResourceID(w.visible.Key()),
			channel.ResourceID(w.output.Key()),
			framer.ResourceIDs(channel.Keys{actions.Key()})[0],
		))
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
		w.receive = func() []string {
			GinkgoHelper()
			var samples []string
			res := MustSucceed(client.Receive())
			for _, series := range res.Frame.Get(actions.Key()).Series {
				for sample := range series.Samples() {
					samples = append(samples, string(sample))
				}
			}
			return samples
		}
		return w
	}

	It(
		"Should not stream an edit of a batch that names a channel the subject "+
			"cannot read when a later edit of the batch undoes it",
		func(ctx SpecContext) {
			w := watch(ctx)
			editor := newUser(
				ctx,
				resource.TypeChannel,
				resource.TypeCalculation,
				resource.TypeFramer,
			)
			MustSucceed(execBatch(ctx, editor, fmt.Sprintf(`{"requests": [
				{
					"endpoint": "/channel/dispatch",
					"payload": {"key": %[1]d, "actions": [{"type": "set", "set": {
						"path": ["expression"], "value": "return %[2]s * 2"
					}}]}
				},
				{
					"endpoint": "/channel/dispatch",
					"payload": {"key": %[1]d, "actions": [{"type": "set", "set": {
						"path": ["expression"], "value": "return %[3]s * 3"
					}}]}
				}
			]}`, w.output.Key(), w.secret.Name, w.visible.Name)))
			received := w.receive()
			Expect(received).ToNot(BeEmpty())
			for _, s := range received {
				Expect(s).ToNot(ContainSubstring(w.secret.Name))
			}
		},
		SpecTimeout(30*time.Second),
	)

	It(
		"Should not stream an edit of a dispatch that names a channel the subject "+
			"cannot read when a later edit of the dispatch undoes it",
		func(ctx SpecContext) {
			w := watch(ctx)
			setExpression := func(format, name string) calculation.Action {
				return calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"expression"},
					Value: fmt.Sprintf(format, name),
				})
			}
			dispatch := func(acts ...calculation.Action) {
				GinkgoHelper()
				req := apicalculation.DispatchRequest{
					Key:     w.calculation.Key,
					Actions: acts,
				}
				Expect(post(rootToken, "/api/v1/calculation/dispatch", req, nil)).
					To(Succeed())
			}
			dispatch(
				setExpression("return %s * 2", w.secret.Name),
				setExpression("return %s * 3", w.visible.Name),
			)
			// The viewer reads the next edit, so it marks the end of what to check.
			marker := fmt.Sprintf("return %s * 4", w.visible.Name)
			dispatch(setExpression("return %s * 4", w.visible.Name))
			var received []string
			for !slices.ContainsFunc(received, func(s string) bool {
				return strings.Contains(s, marker)
			}) {
				received = append(received, w.receive()...)
			}
			for _, s := range received {
				Expect(s).ToNot(ContainSubstring(w.secret.Name))
			}
		},
		SpecTimeout(30*time.Second),
	)
})
