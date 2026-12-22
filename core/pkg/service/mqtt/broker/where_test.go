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
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, ContinueOnFailure, func() {
	var (
		v       vectors.Vectors[broker.Broker, broker.Where]
		whereDB *gorp.DB
		svc     *broker.Service
	)
	v = MustSucceed(vectors.Read[broker.Broker, broker.Where]("mqtt_brokers"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		secrets := secrettestutil.OpenService(
			ctx,
			whereDB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(broker.OpenService(ctx, broker.ServiceConfig{
			DB:     whereDB,
			Status: env.Status,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      whereDB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: env.Rack,
		}))
		env.CreateRacks(ctx, vectors.Distinct(v, func(d broker.Broker) rack.Key {
			return d.Rack
		})...)
		vectors.Create(ctx, whereDB, v)
	})

	vectors.DescribeCases(
		v,
		broker.MatchWhere,
		func() broker.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	vectors.ItRejectsInvalidLines(broker.MatchWhere, "name")
})
