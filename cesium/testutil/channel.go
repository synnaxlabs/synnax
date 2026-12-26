// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds the helpers that specs of Cesium and its callers use to
// describe the channels that they write.
package testutil

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/telem"
)

// Channel describes a channel that a spec writes: its key, data type, and index.
type Channel = channel.Channel

// Concurrency is the concurrency of a channel's writers.
type Concurrency = channel.Concurrency

// Types returns the data type of each of chs by key, for WriterConfig.Types.
func Types(chs ...Channel) map[channel.Key]telem.DataType {
	types := make(map[channel.Key]telem.DataType, len(chs))
	for _, ch := range chs {
		types[ch.Key] = ch.DataType
	}
	return types
}
