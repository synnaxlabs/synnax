// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readPoints returns device for each channel that entries write.
func readPoints(device resource.ID, entries []ReadEntry) []config.Point {
	return lo.FlatMap(entries, func(e ReadEntry, _ int) []config.Point {
		return read.Points(
			config.Point{Device: device, Disabled: e.Disabled},
			e.Messages...,
		)
	})
}

// writePoints returns device for each channel that targets send.
func writePoints(device resource.ID, targets []WriteTarget) []config.Point {
	return lo.FlatMap(targets, func(t WriteTarget, _ int) []config.Point {
		return write.Points(
			config.Point{Device: device, Disabled: t.Disabled},
			t.Message,
		)
	})
}
