// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// ReadPoints returns at for each channel that a task writes the fields of messages to.
func ReadPoints(at config.Point, messages ...ReadMessage) []config.Point {
	return lo.FlatMap(messages, func(m ReadMessage, _ int) []config.Point {
		return lo.Map(m.Bindings, func(b ReadBinding, _ int) config.Point {
			at.Channel = b.Channel
			return at
		})
	})
}

// WritePoints returns at for each channel that a task fills the fields of message from.
func WritePoints(at config.Point, message WriteMessage) []config.Point {
	return lo.FilterMap(
		message.Bindings,
		func(b WriteBinding, _ int) (config.Point, bool) {
			v, ok := b.Variant.(ChannelWriteBinding)
			at.Channel = v.Channel
			return at, ok
		},
	)
}
