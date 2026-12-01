// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// variant returns v as a T, and fails the spec when v is not one.
func variant[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}

var _ = Describe("Cutover", func() {
	var (
		cdb      *gorp.DB
		racks    *rack.Service
		statuses *status.Service
		devices  *device.Service
	)
	BeforeEach(func(ctx SpecContext) {
		cdb = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(cdb.Run)
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: cdb}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: cdb}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         cdb,
			HostKey:    1,
			Status:     statuses,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, cdb, roles)),
			// No Driver reports for the rack, so a check would overwrite statuses.
			HealthCheckInterval: telem.Hour,
		}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     cdb,
			Status: statuses,
			Rack:   racks,
		}))
	})

	open := func(ctx SpecContext) *modbus.Service {
		GinkgoHelper()
		return MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:     cdb,
			Status: statuses,
			Legacy: devices,
		}))
	}

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "10.0.0.5:502",
			Make:       mk,
			Model:      "Modbus",
			Name:       "Pump PLC",
			Properties: props,
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	retrieve := func(
		ctx SpecContext,
		svc *modbus.Service,
		dev device.Device,
	) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, cdb)).To(Succeed())
		return s
	}

	move := func(ctx SpecContext, props map[string]any) server.Server {
		GinkgoHelper()
		dev := create(ctx, "Modbus", props)
		s := retrieve(ctx, open(ctx), dev)
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
		return s
	}

	quarantined := func(ctx SpecContext, props map[string]any) {
		GinkgoHelper()
		dev := create(ctx, "Modbus", props)
		svc := open(ctx)
		b, closer := MustSucceed2(cdb.Get([]byte("sy_device_quarantine/" + dev.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(dev.Key))
		Expect(svc.Servers.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	}

	Describe("Connection", func() {
		It("Should move a device with no transport as TCP", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"host":       "10.0.0.5",
					"port":       502,
					"swap_bytes": true,
					"timeout_ms": 250,
				},
			})
			Expect(s.Name).To(Equal("Pump PLC"))
			Expect(s.Rack).To(Equal(racks.EmbeddedKey))
			tcp := variant[server.TCPConnection](s.Connection.Variant)
			Expect(tcp.Address).To(Equal(net.Address{Host: "10.0.0.5"}))
			Expect(tcp.UnitID).To(Equal(uint8(255)))
			Expect(tcp.BytesSwapped).To(BeTrue())
			Expect(tcp.WordsSwapped).To(BeFalse())
			Expect(tcp.Timeout).To(Equal(250 * telem.Millisecond))
			Expect(tcp.Retries).To(Equal(uint8(1)))
		})

		It("Should keep a port other than 502", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"transport": "tcp",
					"host":      "plc.local",
					"port":      5020,
				},
			})
			tcp := variant[server.TCPConnection](s.Connection.Variant)
			Expect(tcp.Address.Port).To(Equal(new(uint16(5020))))
		})

		It("Should move a serial connection", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"transport":   "rtu",
					"serial_port": "/dev/ttyUSB0",
					"baud_rate":   9600,
					"parity":      "none",
					"stop_bits":   2,
					"swap_words":  true,
				},
			})
			rtu := variant[server.RtuConnection](s.Connection.Variant)
			Expect(rtu.SerialPort).To(Equal("/dev/ttyUSB0"))
			Expect(rtu.BaudRate).To(Equal(server.BaudRateB9600))
			Expect(rtu.Parity).To(Equal(server.ParityNone))
			Expect(rtu.StopBits).To(Equal(server.StopBitsTwo))
			Expect(rtu.UnitID).To(Equal(uint8(1)))
			Expect(rtu.WordsSwapped).To(BeTrue())
		})

		It("Should move the requests into a request policy", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
				"requests": map[string]any{
					"max_registers":        60,
					"max_gap":              500,
					"write_codes":          "single",
					"mask_write_supported": true,
					"delay_ms":             20,
				},
			})
			p := s.RequestPolicy
			Expect(p.MaxReadRegisters).To(Equal(uint16(60)))
			Expect(p.MaxWriteRegisters).To(Equal(uint16(123)))
			Expect(p.MaxGap).To(Equal(uint16(125)))
			Expect(p.WriteFunction).To(Equal(server.WriteFunctionSingle))
			Expect(p.MaskWriteSupported).To(BeTrue())
			Expect(p.Delay).To(Equal(20 * telem.Millisecond))
		})

		It("Should carry the status of a device", func(ctx SpecContext) {
			dev := create(ctx, "modbus", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
			})
			prev := device.Status{
				Owner:   new(dev.ResourceID()),
				Name:    dev.Name,
				Time:    telem.TimeStamp(42),
				Variant: status.VariantSuccess,
				Message: "Connected",
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return statuses.NewWriter(tx).Set(ctx, &prev)
			})).To(Succeed())
			s := retrieve(ctx, open(ctx), dev)
			var got server.Status
			Expect(statuses.NewRetrieve[server.StatusDetails]().
				Where(status.MatchOwners[server.StatusDetails](server.ResourceID(s.Key))).
				Entry(&got).
				Exec(ctx, cdb)).To(Succeed())
			Expect(got.Time).To(Equal(telem.TimeStamp(42)))
			Expect(got.Message).To(Equal("Connected"))
		})

		DescribeTable("Should quarantine a device", func(
			ctx SpecContext,
			props map[string]any,
		) {
			quarantined(ctx, props)
		},
			Entry("with an empty host", map[string]any{
				"connection": map[string]any{"host": "", "port": 502},
			}),
			Entry("with port 0", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 0},
			}),
			Entry("whose properties do not decode", map[string]any{"connection": 5}),
			Entry("with an unknown transport", map[string]any{
				"connection": map[string]any{
					"transport": "udp",
					"host":      "plc",
					"port":      502,
				},
			}),
			Entry("with a bad baud rate", map[string]any{
				"connection": map[string]any{
					"transport":   "rtu",
					"serial_port": "COM3",
					"baud_rate":   1234,
				},
			}),
		)
	})

	It("Should skip devices of other makes", func(ctx SpecContext) {
		other := create(ctx, "NI", map[string]any{})
		open(ctx)
		Expect(devices.NewRetrieve().
			Where(device.MatchKeys(other.Key)).
			Exists(ctx, cdb)).To(BeTrue())
	})
})
