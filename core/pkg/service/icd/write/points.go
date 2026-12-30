// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// Points returns at for each channel that a task fills the fields of message from.
func Points(at config.Point, message icd.WriteMessage) []config.Point {
	return lo.FilterMap(
		message.Bindings,
		func(b icd.WriteBinding, _ int) (config.Point, bool) {
			v, ok := b.Variant.(icd.ChannelWriteBinding)
			at.Channel = v.Channel
			return at, ok
		},
	)
}
