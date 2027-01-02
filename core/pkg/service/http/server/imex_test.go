// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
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
		certs := openCertificates(
			ctx, env.DB, secrets, env.Status, env.Rack.EmbeddedKey,
		)
		svc := MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          env.DB,
			Status:      env.Status,
			Secret:      secrets,
			Certificate: certs,
		}))
		tx := DeferClose(env.DB.OpenTx())
		d := defaults.Fill(server.Server{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "Fridge",
			Address: net.Address{Host: "fridge"},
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
