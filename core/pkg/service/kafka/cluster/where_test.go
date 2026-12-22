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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, ContinueOnFailure, func() {
	var (
		v       vectors.Vectors[cluster.Cluster, cluster.Where]
		whereDB *gorp.DB
		svc     *cluster.Service
	)
	v = MustSucceed(vectors.Read[cluster.Cluster, cluster.Where]("kafka_clusters"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		secrets := secrettestutil.OpenService(
			ctx,
			whereDB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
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
		env.CreateRacks(ctx, vectors.Distinct(v, func(d cluster.Cluster) rack.Key {
			return d.Rack
		})...)
		vectors.Create(ctx, whereDB, v)
	})

	vectors.DescribeCases(
		v,
		cluster.MatchWhere,
		func() cluster.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	vectors.ItRejectsInvalidLines(cluster.MatchWhere, "name")
})
