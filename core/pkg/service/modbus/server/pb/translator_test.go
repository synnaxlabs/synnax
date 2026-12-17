// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a server with its unions and bindings", func() {
		port := uint16(5020)
		s := server.Server{
			Key:  uuid.New(),
			Rack: rack.NewKey(1, 2),
			Name: "PLC",
			Connection: server.Connection{Variant: server.TCPConnection{
				BaseConnection: server.BaseConnection{
					BytesSwapped: true,
					Timeout:      telem.Second,
					Retries:      2,
				},
				Address: net.Address{Host: "plc.local", Port: &port},
				UnitID:  3,
			}},
			RequestPolicy: server.RequestPolicy{
				MaxReadRegisters:  100,
				MaxWriteRegisters: 50,
				MaxReadBits:       1000,
				MaxWriteBits:      900,
				MaxGap:            10,
				WriteFunction:     server.WriteFunctionSingle,
				Delay:             telem.Millisecond,
			},
			Reads: []server.Read{
				{
					Key: "2",
					Location: server.Location{Variant: server.HoldingRegisterLocation{
						BaseLocation: server.BaseLocation{Address: 40},
						Value: server.Value{Variant: server.WholeValue{
							Number: server.Number{
								DataType: telem.NumericDataTypeFloat32,
							},
						}},
					}},
					Index:   1,
					Channel: 2,
				},
				{
					Key: "3",
					Location: server.Location{Variant: server.InputRegisterLocation{
						Value: server.Value{
							Variant: server.StringValue{Length: 8},
						},
					}},
					Index:   1,
					Channel: 3,
				},
				{
					Key: "4",
					Location: server.Location{Variant: server.DiscreteInputLocation{
						BaseLocation: server.BaseLocation{Address: 7},
					}},
					Index:   1,
					Channel: 4,
				},
			},
			Writes: []server.Write{{
				Key: "5",
				Location: server.WriteLocation{
					Variant: server.HoldingRegisterWriteLocation{
						Value: server.WriteValue{Variant: server.BitWriteValue{
							RegisterBit: server.RegisterBit{Bit: 5},
						}},
					},
				},
				Channel: 5,
			}},
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	It("Should round trip an RTU connection", func() {
		c := server.Connection{Variant: server.RtuConnection{
			SerialPort: "/dev/ttyUSB0",
			BaudRate:   server.BaudRateB9600,
			Parity:     server.ParityNone,
			StopBits:   server.StopBitsTwo,
			UnitID:     7,
		}}
		encoded := MustSucceed(pb.ConnectionToPB(c))
		Expect(pb.ConnectionFromPB(encoded)).To(Equal(c))
	})
})
