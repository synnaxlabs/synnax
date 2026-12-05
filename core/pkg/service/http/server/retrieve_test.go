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
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *server.Service
		breaker    server.Server
	)
	BeforeEach(func(ctx SpecContext) {
		retrieveDB = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(retrieveDB.Run)
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: retrieveDB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: retrieveDB}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: retrieveDB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: retrieveDB}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      retrieveDB,
			HostKey: 1,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, retrieveDB, roleSvc),
			),
		}))
		secrets := secrettestutil.OpenService(
			ctx,
			retrieveDB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     retrieveDB,
			Status: stat,
			Secret: secrets,
			Certificate: openCertificates(
				ctx,
				retrieveDB,
				secrets,
				stat,
				racks.EmbeddedKey,
			),
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) server.Server {
			var s server.Server
			s.SetDefaults()
			s.Rack = racks.EmbeddedKey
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
