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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *environment.Service
		breaker    environment.Environment
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		var secrets *secret.Service
		svc, secrets, _ = openService(ctx, retrieveDB, env.Status, env.Rack, nil)
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := env.Rack.NewWriter(tx).Apply(
				ctx,
				env.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{environment.Integration},
				}),
			); err != nil {
				return err
			}
			apiKey := secret.Secret{Variant: secret.StoredSecret{
				Base: secret.Base{Name: uuid.New().String()},
			}}
			if err := secrets.NewWriter(tx).
				Create(ctx, &apiKey, []byte("key")); err != nil {
				return err
			}
			for _, name := range []string{"Valve", "amber", "Breaker"} {
				e := environment.Environment{
					Rack:    env.Rack.EmbeddedKey,
					Name:    name,
					Address: net.Address{Host: "api.siftstack.com"},
					Transport: environment.Transport{
						Variant: environment.PlaintextTransport{},
					},
					APIKey: new(apiKey.Base().Key),
				}
				if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
					return err
				}
				if name == "Breaker" {
					breaker = e
				}
			}
			return nil
		})).To(Succeed())
	})
	names := func(ctx SpecContext, q environment.Retrieve) []string {
		GinkgoHelper()
		var res []environment.Environment
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(e environment.Environment, _ int) string {
			return e.Name
		})
	}

	svctestutil.DescribeNameOrder(
		"environments",
		environment.OrderByName,
		func(dir gorp.Direction) environment.Order {
			return environment.OrderByNameAfter(dir, breaker.Name, breaker.Key)
		},
		func(ctx SpecContext, o environment.Order) []string {
			return names(ctx, svc.NewRetrieve().OrderBy(o))
		},
	)
})
