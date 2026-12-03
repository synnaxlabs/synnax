// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *broker.Service
		breaker    broker.Broker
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
		svc = MustOpen(broker.OpenService(ctx, broker.ServiceConfig{
			DB:     retrieveDB,
			Status: stat,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      retrieveDB,
					Secret:  secrets,
					Status:  stat,
					Rack:    racks.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: racks,
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) broker.Broker {
			var b broker.Broker
			b.SetDefaults()
			b.Key = uuid.New()
			b.Rack = racks.EmbeddedKey
			b.Name = name
			b.Address = net.Address{Host: "mqtt.example.com"}
			return b
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[broker.Key, broker.Broker]().
				Entries(&created).
				Exec(ctx, tx)
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q broker.Retrieve) []string {
		GinkgoHelper()
		var res []broker.Broker
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(b broker.Broker, _ int) string { return b.Name })
	}

	DescribeTable(
		"Should walk the brokers by name, ignoring case",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			q := svc.NewRetrieve().OrderBy(broker.OrderByName(dir))
			Expect(names(ctx, q)).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"amber", "Breaker", "Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"Valve", "Breaker", "amber"}),
	)

	DescribeTable(
		"Should start strictly past the name and key",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			o := broker.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			Expect(names(ctx, svc.NewRetrieve().OrderBy(o))).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"amber"}),
	)
})
