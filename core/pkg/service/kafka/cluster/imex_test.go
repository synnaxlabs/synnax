// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Imports", func() {
	open := func(ctx SpecContext) Devices {
		GinkgoHelper()
		env := racktestutil.OpenServices(ctx)
		secrets := secrettestutil.OpenService(
			ctx, env.DB, secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      env.DB,
			Secret:  secrets,
			Status:  env.Status,
			Rack:    env.Rack.EmbeddedKey,
			HostKey: 1,
		}))
		svc := MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
			DB:          env.DB,
			Status:      env.Status,
			Secret:      secrets,
			Certificate: certs,
			Rack:        env.Rack,
		}))
		tx := DeferClose(env.DB.OpenTx())
		Expect(env.Rack.NewWriter(tx).Apply(
			ctx,
			env.Rack.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{cluster.Integration},
			}),
		)).To(Succeed())
		d := defaults.Fill(cluster.Cluster{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "Fridge",
			Brokers: []net.Address{{Host: "fridge"}},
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
