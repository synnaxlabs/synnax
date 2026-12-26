// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = racktestutil.DescribeWhere(
	"logix_controllers",
	controller.MatchWhere,
	"name",
	func(d controller.Controller) rack.Key { return d.Rack },
	func(ctx context.Context, env *racktestutil.Services) func() controller.Retrieve {
		svc := MustOpen(controller.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		return svc.NewRetrieve
	},
)
