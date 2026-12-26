// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readPoints returns the server that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, server.ResourceID)
	return lo.FlatMap(c.Endpoints, func(e ReadEndpoint, _ int) []config.Point {
		return read.Points(
			config.Point{Device: dev, Disabled: e.Disabled},
			e.Messages...,
		)
	})
}

// writePoints returns the server that c writes the samples of each channel to.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, server.ResourceID)
	return lo.FlatMap(c.Endpoints, func(e WriteEndpoint, _ int) []config.Point {
		if e.Message == nil {
			return nil
		}
		return write.Points(
			config.Point{Device: dev, Disabled: e.Disabled},
			*e.Message,
		)
	})
}
