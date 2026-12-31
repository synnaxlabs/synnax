// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds helpers for the Cesium specs.
package testutil

import (
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/cesium/internal/channel"
)

// EventuallyTimeout is the default timeout of Eventually in Cesium specs. Specs wait on
// work that Run, Close, and unlinks do in the background. The race build on a loaded CI
// runner can stall that work past the 1 s default of Gomega.
const EventuallyTimeout = 10 * time.Second

var k atomic.Int64

func GenerateChannelKey() channel.Key {
	return channel.Key(k.Add(1))
}

// Version returns a state.Config.Version that gives each data type the segment format
// version v.
func Version(v uint16) func(dataType uint8) uint16 {
	return func(uint8) uint16 { return v }
}
