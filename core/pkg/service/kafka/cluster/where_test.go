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
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = racktestutil.DescribeWhere(
	"kafka_clusters",
	cluster.MatchWhere,
	"name",
	func(d cluster.Cluster) rack.Key { return d.Rack },
	func(ctx context.Context, env *racktestutil.Services) func() cluster.Retrieve {
		secrets := secrettestutil.OpenService(
			ctx,
			env.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc := MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      env.DB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: env.Rack,
		}))
		return svc.NewRetrieve
	},
)
