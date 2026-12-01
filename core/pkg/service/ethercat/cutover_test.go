// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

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

	open := func(ctx SpecContext) *ethercat.Service {
		GinkgoHelper()
		return MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:     cdb,
			Status: statuses,
			Device: devices,
			Legacy: devices,
		}))
	}

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "eth0",
			Make:       mk,
			Model:      "slave",
			Name:       "EL3104",
			Properties: props,
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	slaveOf := func(ctx SpecContext, svc *ethercat.Service, d device.Device) slave.Slave {
		GinkgoHelper()
		var s slave.Slave
		Expect(svc.Slaves.NewRetrieve().
			Where(slave.MatchKeys(device.TypedKey(d.Key))).
			Entry(&s).
			Exec(ctx, cdb)).To(Succeed())
		return s
	}

	masters := func(ctx SpecContext, svc *ethercat.Service) []master.Master {
		GinkgoHelper()
		var ms []master.Master
		Expect(svc.Masters.NewRetrieve().Entries(&ms).Exec(ctx, cdb)).To(Succeed())
		return ms
	}

	quarantined := func(d device.Device) {
		GinkgoHelper()
		b, closer := MustSucceed2(cdb.Get([]byte("sy_device_quarantine/" + d.Key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(d.Key))
	}

	It("Should move the slaves of a network under one master in bus order", func(
		ctx SpecContext,
	) {
		second := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"position": 1,
		})
		first := create(ctx, "EtherCAT", map[string]any{
			"network":      "eth0",
			"position":     0,
			"network_name": "Ethernet 2",
			"serial":       7,
			"vendor_id":    2,
			"product_code": 3,
			"revision":     4,
		})
		svc := open(ctx)
		ms := masters(ctx, svc)
		Expect(ms).To(HaveLen(1))
		Expect(ms[0].Interface).To(Equal("eth0"))
		Expect(ms[0].Name).To(Equal("Ethernet 2"))
		Expect(ms[0].NetworkName).To(Equal("Ethernet 2"))
		Expect(ms[0].Rack).To(Equal(racks.EmbeddedKey))
		Expect(ms[0].Slaves).To(Equal([]uuid.UUID{
			device.TypedKey(first.Key),
			device.TypedKey(second.Key),
		}))
		s := slaveOf(ctx, svc, first)
		Expect(s.Master).To(Equal(ms[0].Key))
		Expect(s.Name).To(Equal("EL3104"))
		Expect(s.Serial).To(Equal(uint32(7)))
		Expect(s.VendorID).To(Equal(uint32(2)))
		Expect(s.ProductCode).To(Equal(uint32(3)))
		Expect(s.Revision).To(Equal(uint32(4)))
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	})

	It("Should name a master by its interface without a network name", func(
		ctx SpecContext,
	) {
		create(ctx, "ethercat", map[string]any{"network": "eth0"})
		create(ctx, "ethercat", map[string]any{"network": "igh:0"})
		ms := masters(ctx, open(ctx))
		Expect(ms).To(ConsistOf(
			HaveField("Name", "eth0"),
			HaveField("Name", "igh:0"),
		))
	})

	It("Should move the flags of a slave", func(ctx SpecContext) {
		off := create(ctx, "ethercat", map[string]any{
			"network":     "eth0",
			"enabled":     false,
			"switched_at": 42,
			"identifier":  "x",
		})
		on := create(ctx, "ethercat", map[string]any{
			"network":    "eth0",
			"position":   1,
			"identifier": "pump_1",
		})
		svc := open(ctx)
		s := slaveOf(ctx, svc, off)
		Expect(s.Disabled).To(BeTrue())
		Expect(s.SwitchedAt).To(Equal(new(telem.TimeStamp(42))))
		Expect(s.Identifier).To(BeEmpty())
		s = slaveOf(ctx, svc, on)
		Expect(s.Disabled).To(BeFalse())
		Expect(s.SwitchedAt).To(BeNil())
		Expect(s.Identifier).To(Equal("pump_1"))
	})

	It("Should drop each entry outside the PDO range of its direction", func(
		ctx SpecContext,
	) {
		entry := func(pdo int, pdoName string) map[string]any {
			return map[string]any{
				"name":       "Value",
				"pdo_name":   pdoName,
				"pdo_index":  pdo,
				"index":      0x6000,
				"sub_index":  1,
				"bit_length": 16,
				"data_type":  "int16",
			}
		}
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"pdos": map[string]any{
				"inputs":  []any{entry(0x1A00, "Channel 1"), entry(0x1600, "")},
				"outputs": []any{entry(0x1600, ""), entry(0, "")},
			},
		})
		s := slaveOf(ctx, open(ctx), d)
		Expect(s.PDOs.Inputs).To(HaveLen(1))
		Expect(s.PDOs.Inputs[0].PDOName).To(Equal(new("Channel 1")))
		Expect(s.PDOs.Outputs).To(HaveLen(1))
		Expect(s.PDOs.Outputs[0].PDOName).To(BeNil())
	})

	It("Should clear a serial number that does not fit in 32 bits", func(
		ctx SpecContext,
	) {
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"serial":  1 << 40,
		})
		Expect(slaveOf(ctx, open(ctx), d).Serial).To(BeZero())
	})

	It("Should order slaves with one position by key", func(ctx SpecContext) {
		a := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		b := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		keys := []uuid.UUID{device.TypedKey(a.Key), device.TypedKey(b.Key)}
		if b.Key < a.Key {
			keys[0], keys[1] = keys[1], keys[0]
		}
		Expect(masters(ctx, open(ctx))[0].Slaves).To(Equal(keys))
	})

	It("Should carry the status of a slave", func(ctx SpecContext) {
		d := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		prev := device.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewWriter(tx).Set(ctx, &prev)
		})).To(Succeed())
		open(ctx)
		var got slave.Status
		Expect(statuses.NewRetrieve[slave.StatusDetails]().
			Where(status.MatchOwners[slave.StatusDetails](
				slave.ResourceID(device.TypedKey(d.Key)),
			)).
			Entry(&got).
			Exec(ctx, cdb)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	It("Should quarantine a slave whose properties do not decode", func(
		ctx SpecContext,
	) {
		d := create(ctx, "ethercat", map[string]any{"serial": "7"})
		svc := open(ctx)
		quarantined(d)
		Expect(svc.Slaves.NewRetrieve().Count(ctx, cdb)).To(BeZero())
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	})

	It("Should quarantine each slave of an invalid master", func(ctx SpecContext) {
		a := create(ctx, "ethercat", map[string]any{"network": "not an interface"})
		b := create(ctx, "ethercat", map[string]any{"network": ""})
		svc := open(ctx)
		quarantined(a)
		quarantined(b)
		Expect(masters(ctx, svc)).To(BeEmpty())
		Expect(svc.Slaves.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	})

	It("Should quarantine an invalid slave and leave it out of its master", func(
		ctx SpecContext,
	) {
		good := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		bad := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"position": 1,
			"pdos": map[string]any{"inputs": []any{map[string]any{
				"name":       "Value",
				"pdo_index":  0x1A00,
				"index":      0x6000,
				"bit_length": 0,
			}}},
		})
		svc := open(ctx)
		quarantined(bad)
		ms := masters(ctx, svc)
		Expect(ms).To(HaveLen(1))
		Expect(ms[0].Slaves).To(Equal([]uuid.UUID{device.TypedKey(good.Key)}))
	})

	It("Should leave devices of other makes", func(ctx SpecContext) {
		other := create(ctx, "NI", map[string]any{})
		open(ctx)
		Expect(devices.NewRetrieve().
			Where(device.MatchKeys(other.Key)).
			Exists(ctx, cdb)).To(BeTrue())
	})
})
