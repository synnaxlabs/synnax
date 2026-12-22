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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, ContinueOnFailure, func() {
	var (
		v       vectors.Vectors[server.Server, server.Where]
		whereDB *gorp.DB
		svc     *server.Service
	)
	v = MustSucceed(vectors.Read[server.Server, server.Where]("modbus_servers"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     whereDB,
			Status: env.Status,
		}))
		env.CreateRacks(ctx, vectors.Distinct(v, func(d server.Server) rack.Key {
			return d.Rack
		})...)
		vectors.Create(ctx, whereDB, v)
	})

	vectors.DescribeCases(
		v,
		server.MatchWhere,
		func() server.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	vectors.ItRejectsInvalidLines(server.MatchWhere, "name")
})
