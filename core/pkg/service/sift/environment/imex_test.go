// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Imports", func() {
	open := func(ctx SpecContext) Devices {
		GinkgoHelper()
		env := racktestutil.OpenServices(ctx)
		svc, _, _ := openService(ctx, env.DB, env.Status, env.Rack, nil)
		tx := DeferClose(env.DB.OpenTx())
		Expect(env.Rack.NewWriter(tx).Apply(
			ctx,
			env.Rack.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{environment.Integration},
			}),
		)).To(Succeed())
		d := defaults.Fill(environment.Environment{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "Fridge",
			Address: net.Address{Host: "fridge"},
			Transport: environment.Transport{
				Variant: environment.PlaintextTransport{},
			},
		})
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return Devices{
			Tx:      tx,
			Service: svc,
			Stored:  d.ResourceID(),
			Rack:    env.Rack.EmbeddedKey.ResourceID(),
		}
	}

	ItImportsDevices(open)
})
