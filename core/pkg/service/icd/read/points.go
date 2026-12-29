// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// Points returns at for each channel that a task writes the fields of messages, or
// their raw readings, to.
func Points(at config.Point, messages ...icd.ReadMessage) []config.Point {
	return lo.FlatMap(messages, func(m icd.ReadMessage, _ int) []config.Point {
		return lo.FlatMap(m.Bindings, func(b icd.ReadBinding, _ int) []config.Point {
			return config.InputPoints(b.Channel, b.Raw, at)
		})
	})
}
