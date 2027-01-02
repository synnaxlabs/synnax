// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SecretRedirects", func() {
	It("Should declare a destination for each table that uses secrets", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		l := MustOpenContext(svclayer.Open(ctx, node))
		redirects := MustSucceed(l.SecretRedirects(node.DB))
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Token"},
		}}
		var srv httpserver.Server
		srv.SetDefaults()
		srv.Key, srv.Rack, srv.Name = uuid.New(), l.Rack.EmbeddedKey, "Weather"
		srv.Address = net.Address{Host: "weather.example.com"}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Secret.NewWriter(tx).Create(ctx, &s, []byte("v")); err != nil {
				return err
			}
			srv.Auth = auth.Auth{Variant: auth.BearerAuth{Token: s.Base().Key}}
			return l.HTTP.Servers.NewWriter(tx).Create(ctx, &srv)
		})).To(Succeed())
		record := gorp.Target{
			Table: string(resource.TypeHTTPServer), Key: srv.Key.String(),
		}
		tx := DeferClose(node.DB.OpenTx())
		Expect(redirects(ctx, tx, record)).To(BeEmpty())
		Expect(l.HTTP.Servers.NewWriter(tx).Apply(ctx, srv.Key, httpserver.NewSetAction(
			httpserver.SetPayload{Path: []string{"base_path"}, Value: "/v2"},
		))).To(Succeed())
		Expect(redirects(ctx, tx, record)).To(ConsistOf(record))
	})
})
