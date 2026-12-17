// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package serial_test

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = bustestutil.DescribeService(
	"serial",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[serial.ReadConfig, serial.WriteConfig, *serial.ReadConfig, *serial.WriteConfig] {
		return MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)
