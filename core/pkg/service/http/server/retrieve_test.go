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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *server.Service
		breaker    server.Server
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		secrets := secrettestutil.OpenService(
			ctx,
			retrieveDB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     retrieveDB,
			Status: env.Status,
			Secret: secrets,
			Certificate: openCertificates(
				ctx,
				retrieveDB,
				secrets,
				env.Status,
				env.Rack.EmbeddedKey,
			),
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) server.Server {
			var s server.Server
			s.SetDefaults()
			s.Rack = env.Rack.EmbeddedKey
			s.Name = name
			s.Address.Host = "weather.example.com"
			return s
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			for i := range created {
				if err := svc.NewWriter(tx).Create(ctx, &created[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, o server.Order) []string {
		GinkgoHelper()
		var res []server.Server
		Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, retrieveDB)).
			To(Succeed())
		return lo.Map(res, func(s server.Server, _ int) string { return s.Name })
	}

	Describe("OrderBy", func() {
		DescribeTable(
			"Should walk the servers by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				Expect(names(ctx, server.OrderByName(dir))).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"amber", "Breaker", "Valve"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"Valve", "Breaker", "amber"},
			),
		)
		DescribeTable(
			"Should start strictly past the name and key",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				o := server.OrderByNameAfter(dir, breaker.Name, breaker.Key)
				Expect(names(ctx, o)).To(Equal(expected))
			},
			Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
			Entry("descending", gorp.DirectionDesc, []string{"amber"}),
		)
	})
})
