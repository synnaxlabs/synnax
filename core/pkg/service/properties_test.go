// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/udp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Device properties", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
	})

	newDevice := func(deviceMake string, props msgpack.EncodedJSON) device.Device {
		return device.Device{
			Key:        UniqueChannelName(),
			Rack:       layer.Rack.EmbeddedKey,
			Name:       deviceMake,
			Make:       deviceMake,
			Model:      deviceMake,
			Location:   deviceMake,
			Properties: props,
		}
	}

	create := func(ctx SpecContext, dev device.Device) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Device.NewWriter(tx).Create(ctx, &dev)
		})
	}

	DescribeTable("Should refuse a bus device whose properties fail to validate",
		func(
			ctx SpecContext,
			deviceMake string,
			props msgpack.EncodedJSON,
			path string,
			message string,
		) {
			err := create(ctx, newDevice(deviceMake, props))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(path + ": " + message)))
		},
		Entry("serial with no port", serial.Make, msgpack.EncodedJSON{
			"baud_rate": 9600,
			"data_bits": 8,
		}, "properties.port", "required"),
		Entry("serial with too few data bits", serial.Make, msgpack.EncodedJSON{
			"port":      "/dev/ttyUSB0",
			"baud_rate": 9600,
			"data_bits": 4,
		}, "properties.data_bits", "must be greater than or equal to 5"),
		Entry("TCP with no host", tcp.Make, msgpack.EncodedJSON{
			"port": 502,
		}, "properties.host", "required"),
		Entry("UDP with a remote with no port", udp.Make, msgpack.EncodedJSON{
			"remote": map[string]any{"host": "127.0.0.1"},
		}, "properties.remote.port", "must be greater than or equal to 1"),
		Entry("UDP with a local address that is not an IP address", udp.Make,
			msgpack.EncodedJSON{"local_address": "localhost", "local_port": 5032},
			"properties.local_address", "must be an IP address"),
		Entry("UDP with no local port and no remote", udp.Make, msgpack.EncodedJSON{
			"local_address": "127.0.0.1",
		}, "properties.local_port", "is required when the device has no remote"),
	)

	DescribeTable("Should refuse malformed read channels on a TCP or UDP device",
		func(ctx SpecContext, deviceMake string, props msgpack.EncodedJSON) {
			props["read"] = map[string]any{
				"entry#message": map[string]any{"index": "seven"},
			}
			err := create(ctx, newDevice(deviceMake, props))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(`"/read/entry#message/index"`)))
		},
		Entry("TCP", tcp.Make, msgpack.EncodedJSON{"host": "127.0.0.1", "port": 502}),
		Entry("UDP", udp.Make, msgpack.EncodedJSON{"local_port": 5032}),
	)

	DescribeTable("Should refuse malformed write channels on a bus device",
		func(ctx SpecContext, deviceMake string, props msgpack.EncodedJSON) {
			props["write"] = map[string]any{"target#field": "seven"}
			err := create(ctx, newDevice(deviceMake, props))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(`"/write/target#field"`)))
		},
		Entry("serial", serial.Make, msgpack.EncodedJSON{
			"port":      "/dev/ttyUSB0",
			"baud_rate": 9600,
			"data_bits": 8,
		}),
		Entry("TCP", tcp.Make, msgpack.EncodedJSON{"host": "127.0.0.1", "port": 502}),
		Entry("UDP", udp.Make, msgpack.EncodedJSON{"local_port": 5032}),
	)

	write := map[string]any{"target#field": 9}

	read := map[string]any{
		"entry#message": map[string]any{
			"index":    7,
			"channels": map[string]any{"/flow": 8},
		},
	}

	DescribeTable(
		"Should create a bus device whose properties validate",
		func(ctx SpecContext, deviceMake string, props msgpack.EncodedJSON) {
			Expect(create(ctx, newDevice(deviceMake, props))).To(Succeed())
		},
		Entry("serial", serial.Make, msgpack.EncodedJSON{
			"port":      "/dev/ttyUSB0",
			"baud_rate": 9600,
			"data_bits": 8,
		}),
		Entry("serial with write channels", serial.Make, msgpack.EncodedJSON{
			"port":      "/dev/ttyUSB0",
			"baud_rate": 9600,
			"data_bits": 8,
			"write":     write,
		}),
		Entry("TCP", tcp.Make, msgpack.EncodedJSON{"host": "127.0.0.1", "port": 502}),
		Entry("TCP with write channels", tcp.Make, msgpack.EncodedJSON{
			"host":  "127.0.0.1",
			"port":  502,
			"write": write,
		}),
		Entry("TCP with read channels", tcp.Make, msgpack.EncodedJSON{
			"host": "127.0.0.1",
			"port": 502,
			"read": read,
		}),
		Entry(
			"UDP with a local port",
			udp.Make,
			msgpack.EncodedJSON{"local_port": 5032},
		),
		Entry("UDP with read channels", udp.Make, msgpack.EncodedJSON{
			"local_port": 5032,
			"read":       read,
		}),
		Entry("UDP with write channels", udp.Make, msgpack.EncodedJSON{
			"local_port": 5032,
			"write":      write,
		}),
		Entry("UDP with a remote", udp.Make, msgpack.EncodedJSON{
			"remote": map[string]any{"host": "127.0.0.1", "port": 5031},
		}),
	)
})
