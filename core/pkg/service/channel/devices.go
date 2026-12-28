// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
)

// DeviceChannelsFunc returns the keys of the channels that tasks read or write on any
// of devices, as snap holds them.
type DeviceChannelsFunc func(
	ctx context.Context,
	snap gorp.Snapshot,
	devices []resource.ID,
) (Keys, error)

// errNoDeviceChannels fails a query with MatchDevices on a Service with no
// DeviceChannels.
var errNoDeviceChannels = errors.New(
	"the channel service has no source of the channels of devices",
)

// MatchDevices returns a filter for the channels that tasks read or write on any of
// devices, whether or not a subject can retrieve the tasks. A device that
// Retrieve.Allow refuses matches nothing. A query with the filter fails when the
// Service has no DeviceChannels.
func MatchDevices(devices ...resource.ID) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Channel] {
		return gorp.MatchKeysFunc[Key, *Channel](func(ctx gorp.Context) ([]Key, error) {
			if r.devices == nil {
				return nil, errNoDeviceChannels
			}
			readable := devices
			if allowed := r.access.allowed; allowed != nil {
				readable = lo.Filter(devices, func(id resource.ID, _ int) bool {
					return allowed(id)
				})
			}
			return r.devices(ctx, ctx.Snapshot, readable)
		})
	}
}
