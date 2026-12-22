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
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Where", Ordered, ContinueOnFailure, func() {
	var (
		v       vectors.Vectors[server.Server, server.Where]
		whereDB *gorp.DB
		svc     *server.Service
	)
	v = MustSucceed(vectors.Read[server.Server, server.Where]("opcua_servers"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		whereDB = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(whereDB.Run)
		e := openEnv(ctx, whereDB)
		racks := e.racks
		svc = e.svc
		rackKeys := lo.Uniq(lo.MapToSlice(v.Records, func(
			_ string,
			d server.Server,
		) rack.Key {
			return d.Rack
		}))
		for _, k := range rackKeys {
			r := rack.Rack{Key: k, Name: "Rack"}
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return racks.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
		}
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
