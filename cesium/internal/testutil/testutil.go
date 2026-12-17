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

	"github.com/synnaxlabs/cesium"
)

var k atomic.Int64

func GenerateChannelKey() cesium.ChannelKey {
	return cesium.ChannelKey(k.Add(1))
}
