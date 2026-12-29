// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// tagAddress names a Sparkplug B tag by its path on the broker, without the parts that
// are empty.
func tagAddress(parts ...string) string {
	return strings.Join(lo.Compact(parts), "/")
}

// readPoints returns the topic or tag that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, broker.ResourceID)
	return lo.FlatMap(c.Entries, func(e ReadEntry, _ int) []config.Point {
		switch v := e.Variant.(type) {
		case PlainReadEntry:
			return read.Points(
				config.Point{Device: dev, Address: v.Topic, Disabled: v.Disabled},
				v.Messages...,
			)
		case SparkplugReadEntry:
			return config.InputPoints(v.Channel, v.Raw, config.Point{
				Device:   dev,
				Address:  tagAddress(v.Group, v.EdgeNode, v.Device, v.Tag),
				Disabled: v.Disabled,
			})
		default:
			return nil
		}
	})
}

// writePoints returns the topic or tag that c writes the samples of each channel to.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, broker.ResourceID)
	return lo.FlatMap(c.Targets, func(t WriteTarget, _ int) []config.Point {
		switch v := t.Variant.(type) {
		case PlainWriteTarget:
			return write.Points(
				config.Point{Device: dev, Address: v.Topic, Disabled: v.Disabled},
				v.Message,
			)
		case SparkplugWriteTarget:
			cmd, ok := v.Command.Variant.(ChannelWriteCommand)
			if !ok {
				return nil
			}
			return []config.Point{{
				Channel:  cmd.Channel,
				Device:   dev,
				Address:  tagAddress(v.Group, v.EdgeNode, v.Device, v.Tag),
				Disabled: v.Disabled,
			}}
		default:
			return nil
		}
	})
}

// edgePoints returns the tag that c publishes each channel as, and the tag whose
// commands it writes to each command channel.
func edgePoints(c *EdgeConfig) []config.Point {
	dev := config.DeviceID(c.Device, broker.ResourceID)
	return lo.FlatMap(c.Tags, func(t EdgeTag, _ int) []config.Point {
		p := config.Point{
			Channel:  t.Channel,
			Device:   dev,
			Address:  tagAddress(c.Group, c.EdgeNode, t.Name),
			Disabled: t.Disabled,
		}
		cmd, ok := t.Command.Variant.(ChannelEdgeCommand)
		if !ok {
			return []config.Point{p}
		}
		return config.CommandPoints(cmd.Channel, t.Channel, p)
	})
}
