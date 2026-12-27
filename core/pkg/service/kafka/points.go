// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readPoints returns the topic that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, cluster.ResourceID)
	return lo.FlatMap(c.Topics, func(t ReadTopic, _ int) []config.Point {
		return lo.FlatMap(t.Records, func(r ReadRecord, _ int) []config.Point {
			return read.Points(
				config.Point{Device: dev, Address: t.Name, Disabled: r.Disabled},
				r.Messages...,
			)
		})
	})
}

// writePoints returns the topic that c writes the samples of each channel to.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, cluster.ResourceID)
	return lo.FlatMap(c.Targets, func(t WriteTarget, _ int) []config.Point {
		return write.Points(
			config.Point{Device: dev, Address: t.Topic, Disabled: t.Disabled},
			t.Message,
		)
	})
}
