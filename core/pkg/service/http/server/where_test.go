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
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = racktestutil.DescribeWhere(
	"http_servers",
	server.MatchWhere,
	"name",
	func(d server.Server) rack.Key { return d.Rack },
	func(ctx context.Context, env *racktestutil.Services) func() server.Retrieve {
		secrets := secrettestutil.OpenService(
			ctx,
			env.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc := MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Secret: secrets,
			Certificate: openCertificates(
				ctx,
				env.DB,
				secrets,
				env.Status,
				env.Rack.EmbeddedKey,
			),
		}))
		return svc.NewRetrieve
	},
)
