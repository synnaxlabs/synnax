// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DescribeWhere", func() {
	testutil.DescribeWhere(
		"modbus_servers",
		server.MatchWhere,
		"name",
		func(s server.Server) rack.Key { return s.Rack },
		func(ctx context.Context, env *testutil.Services) func() server.Retrieve {
			svc := MustOpen(server.OpenService(ctx, hardware.Config{
				DB:     env.DB,
				Status: env.Status,
			}))
			return svc.NewRetrieve
		},
	)
})
