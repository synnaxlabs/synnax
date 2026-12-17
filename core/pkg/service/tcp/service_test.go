// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tcp_test

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = bustestutil.DescribeService(
	"tcp",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig] {
		return MustOpen(tcp.OpenService(ctx, tcp.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)
