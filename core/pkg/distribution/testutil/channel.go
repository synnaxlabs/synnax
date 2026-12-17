// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
)

// ChannelKeys returns the key of each channel.
func ChannelKeys(channels []channel.Channel) channel.Keys {
	return lo.Map(
		channels,
		func(ch channel.Channel, _ int) channel.Key { return ch.Key() },
	)
}
