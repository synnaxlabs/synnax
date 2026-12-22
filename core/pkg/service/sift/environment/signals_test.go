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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, ContinueOnFailure, func() {
	var (
		env     *svctestutil.Signals
		secrets *secret.Service
		svc     *environment.Service
		apiKey  secret.Secret
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc, secrets, _ = openService(
			ctx,
			env.Node.DB,
			env.Status,
			env.Rack,
			env.Provider,
		)
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Rack.NewWriter(tx).Apply(
				ctx,
				env.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{environment.Integration},
				}),
			)
		})).To(Succeed())
		apiKey = secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		env.Run()
	})

	newEnvironment := func() environment.Environment {
		return environment.Environment{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Pump Environment",
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
			Address:   net.Address{Host: "pump.example.com"},
			APIKey:    new(apiKey.Base().Key),
		}
	}

	svctestutil.ItPublishesEntries(
		"environment",
		func() svctestutil.Entries[
			environment.Environment,
			environment.Action,
			environment.Writer,
		] {
			return svctestutil.Entries[
				environment.Environment,
				environment.Action,
				environment.Writer,
			]{
				Signals:   env,
				Channel:   "sy_sift_environment",
				NewWriter: svc.NewWriter,
				New:       newEnvironment,
				SetName: func(name string) environment.Action {
					return environment.NewSetAction(
						environment.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
