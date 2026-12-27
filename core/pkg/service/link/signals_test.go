// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env    *svctestutil.Signals
		svc    services
		apiKey secret.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = openServices(ctx, env.Node.DB, env.Status, env.Rack, env.Provider, nil)
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			apiKey = svc.createSecret(ctx, tx)
			return nil
		})).To(Succeed())
		env.Run()
	})

	svctestutil.ItPublishesEntries(
		"link",
		func() svctestutil.Entries[link.Link, link.Action, link.Writer] {
			return svctestutil.Entries[link.Link, link.Action, link.Writer]{
				Signals:   env,
				Channel:   "sy_core_link",
				NewWriter: svc.link.NewWriter,
				New: func() link.Link {
					return link.Link{
						Name: "Core A",
						Route: link.Route{Variant: link.DialRoute{
							Address:   net.Address{Host: "core-a.example.com"},
							Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
						}},
						Secret: apiKey,
					}
				},
				SetName: func(name string) link.Action {
					return link.NewSetAction(
						link.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
