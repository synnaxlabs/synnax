// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil builds Modbus servers for tests.
package testutil

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
)

// NewServer returns a valid Modbus TCP server on rk with a new key. The server is not
// stored.
func NewServer(rk rack.Key) server.Server {
	s := server.Server{
		Key:  uuid.New(),
		Rack: rk,
		Name: "plc",
		Connection: server.Connection{Variant: server.TCPConnection{
			BaseConnection: server.BaseConnection{Timeout: telem.Second},
			Address:        net.Address{Host: "127.0.0.1"},
			UnitID:         1,
		}},
	}
	s.RequestPolicy.SetDefaults()
	return s
}
