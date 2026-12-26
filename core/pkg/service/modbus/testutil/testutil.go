// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil builds Modbus servers and tasks for tests.
package testutil

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
)

// NewServer returns a valid Modbus TCP server on rk with a new key and a unique name.
// The
// server is not stored.
func NewServer(rk rack.Key) server.Server {
	s := server.Server{
		Key:  uuid.New(),
		Rack: rk,
		Name: "plc " + uuid.New().String(),
		Connection: server.Connection{Variant: server.TCPConnection{
			BaseConnection: server.BaseConnection{Timeout: telem.Second},
			Address:        net.Address{Host: "127.0.0.1"},
			UnitID:         1,
		}},
	}
	s.RequestPolicy.SetDefaults()
	return s
}

// NewReadTask returns a Modbus read task with a unique name that reads one coil of the
// server device into ch. The task is not stored.
func NewReadTask(device server.Key, ch channel.Key) task.Task {
	return task.Task{
		Name: "modbus_read_" + uuid.New().String(),
		Type: "modbus_read",
		Config: msgpack.EncodedJSON{
			"device": device,
			"channels": []any{map[string]any{
				"type":    "coil",
				"key":     "coil-1",
				"channel": ch,
			}},
		},
	}
}
