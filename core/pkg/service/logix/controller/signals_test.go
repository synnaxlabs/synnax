// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *controller.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(controller.OpenService(ctx, controller.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Rack:    env.Rack,
			Signals: env.Provider,
		}))
		env.Run()
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return enableLogix(ctx, tx, env.Rack)
		})).To(Succeed())
	})

	svctestutil.ItPublishesEntries(
		"controller",
		func() svctestutil.Entries[controller.Controller, controller.Action, controller.Writer] {
			return svctestutil.Entries[controller.Controller, controller.Action, controller.Writer]{
				Signals:   env,
				Channel:   "sy_logix_controller",
				NewWriter: svc.NewWriter,
				New: func() controller.Controller {
					return newController(env.Rack.EmbeddedKey)
				},
				SetName: func(name string) controller.Action {
					return controller.NewSetAction(
						controller.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It(
		"Should publish a create when a channel that a controller holds is deleted",
		func(
			ctx SpecContext,
		) {
			svctestutil.ExpectCreateOnChannelDelete(
				ctx,
				env,
				"sy_logix_controller_action_set",
				func(ch channel.Key) *controller.Controller {
					c := newController(env.Rack.EmbeddedKey)
					c.Key = uuid.New()
					c.Reads = []controller.Read{read("Speed", ch)}
					return &c
				},
			)
		},
	)
})
