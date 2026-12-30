// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Cutover", func() {
	Describe("TypedKey", func() {
		It("Should give a fixed UUIDv5 of the legacy key", func() {
			Expect(device.TypedKey("01BB4F2A").String()).
				To(Equal("81db6043-ec79-570d-aaa2-254c98dad174"))
			Expect(device.TypedKey("01BB4F2B")).
				ToNot(Equal(device.TypedKey("01BB4F2A")))
		})
	})

	var (
		svc     *device.Service
		rackSvc *rack.Service
		stat    *status.Service
		tx      gorp.Tx
		dev     device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
		dev = device.Device{
			Key:        "01BB4F2A",
			Rack:       rackSvc.EmbeddedKey,
			Location:   "dev1",
			Name:       "NI 9205",
			Make:       "NI",
			Model:      "NI 9205",
			Properties: msgpack.EncodedJSON{"identifier": "dev1"},
		}
		Expect(
			gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev),
		).To(Succeed())
	})

	reports := func(ctx SpecContext) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(stat.NewRetrieve[any]().Entries(&all).Exec(ctx, tx)).To(Succeed())
		return lo.Filter(all, func(s status.Status[any], _ int) bool {
			return s.Variant == status.VariantWarning && s.Owner == nil
		})
	}

	Describe("Drop", func() {
		It("Should warn, report the device, and leave it in place", func(
			ctx SpecContext,
		) {
			core, logs := observer.New(zap.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			Expect(device.Drop(
				ctx,
				tx,
				alamos.New("drop", alamos.WithLogger(logger)),
				stat,
				dev,
				errors.Join(
					errors.Wrap(validate.ErrValidation, "bad host"),
					errors.Wrap(validate.ErrValidation, "bad port"),
				),
			)).To(Succeed())
			entries := logs.FilterMessage(
				"dropped a legacy device that cannot move to its typed table",
			).All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(Equal(map[string]any{
				"key":    dev.Key,
				"name":   dev.Name,
				"make":   dev.Make,
				"reason": "bad host\nbad port",
			}))
			Expect(tx.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
				Exists(ctx, tx)).To(BeTrue())
			Expect(reports(ctx)).To(HaveExactElements(And(
				HaveField("Name", dev.Name),
				HaveField("Owner", BeNil()),
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Deleted device in the update"),
				HaveField(
					"Description",
					"The update could not move this `NI` device: "+
						"bad host; bad port. Add the device again, and select it in its "+
						"tasks. A backup from before the update still holds it.",
				),
			)))
		})
	})

	Describe("Report", func() {
		It("Should name a device with no name by its key", func(ctx SpecContext) {
			dev.Name = ""
			Expect(device.Report(ctx, tx, stat, dev, "Moved", "Look at it.")).
				To(Succeed())
			Expect(reports(ctx)).To(HaveExactElements(And(
				HaveField("Name", dev.Key),
				HaveField("Message", "Moved"),
				HaveField("Description", "Look at it."),
				HaveField("Time", BeNumerically(">", 0)),
			)))
		})

		It("Should replace the bytes that are not UTF-8", func(ctx SpecContext) {
			dev.Name = "a\xff"
			Expect(device.Report(ctx, tx, stat, dev, "Moved", "b\xff")).To(Succeed())
			Expect(reports(ctx)).To(HaveExactElements(And(
				HaveField("Name", "a\uFFFD"),
				HaveField("Description", "b\uFFFD"),
			)))
		})
	})

	Describe("ReportPorts", func() {
		It("Should name each port once, in order", func(ctx SpecContext) {
			Expect(device.ReportPorts(
				ctx, tx, stat, dev, []string{"DIO1", "AIN9", "DIO1"},
			)).To(Succeed())
			Expect(reports(ctx)).To(HaveExactElements(And(
				HaveField("Name", dev.Name),
				HaveField("Message", "Removed ports in the update"),
				HaveField(
					"Description",
					"This device does not have these ports, so the "+
						"update left them out: `AIN9`, `DIO1`.",
				),
			)))
		})

		It("Should do nothing with no ports", func(ctx SpecContext) {
			Expect(device.ReportPorts(ctx, tx, stat, dev, nil)).To(Succeed())
			Expect(reports(ctx)).To(BeEmpty())
		})
	})

	Describe("Decode", func() {
		DescribeTable("Should refuse a text that is not UTF-8",
			func(change func(*device.Device)) {
				change(&dev)
				var p struct{}
				Expect(device.Decode(dev, &p)).To(MatchError(validate.ErrValidation))
			},
			Entry("the key", func(d *device.Device) { d.Key = "\xff" }),
			Entry("the name", func(d *device.Device) { d.Name = "\xff" }),
			Entry("the location", func(d *device.Device) { d.Location = "\xff" }),
			Entry("the model", func(d *device.Device) { d.Model = "\xff" }),
			Entry("a property", func(d *device.Device) {
				d.Properties = msgpack.EncodedJSON{"a": "\xff"}
			}),
		)

		It("Should decode the properties and keep the defaults", func() {
			p := struct {
				Identifier string `json:"identifier"`
				Port       int    `json:"port"`
			}{Port: 502}
			Expect(device.Decode(dev, &p)).To(Succeed())
			Expect(p.Identifier).To(Equal("dev1"))
			Expect(p.Port).To(Equal(502))
		})

		It("Should keep a value out of its error", func() {
			dev.Properties = msgpack.EncodedJSON{"port": "hunter2"}
			var p struct {
				Port int `json:"port"`
			}
			err := device.Decode(dev, &p)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).ToNot(MatchError(ContainSubstring("hunter2")))
		})
	})

	Describe("KeepGroup", func() {
		keep := func(ctx SpecContext, g *group.Group) *group.Key {
			GinkgoHelper()
			g.Key, g.Scope = uuid.New(), resource.TypeDevice
			Expect(gorp.NewCreate[group.Key, *group.Group]().Entry(g).Exec(ctx, tx)).
				To(Succeed())
			dev.Group = &g.Key
			return MustSucceed(device.KeepGroup(
				ctx,
				tx,
				alamos.Instrumentation{},
				dev,
				resource.TypeModbusServer,
				dev.Rack.ResourceID(),
			))
		}

		It("Should keep a group under the rack of the record", func(ctx SpecContext) {
			g := group.Group{Name: "Pumps", Parent: new(dev.Rack.ResourceID())}
			Expect(keep(ctx, &g)).To(Equal(&g.Key))
		})

		It("Should drop a group that the record cannot sit in", func(ctx SpecContext) {
			Expect(keep(ctx, &group.Group{Name: "Top"})).To(BeNil())
		})
	})

	Describe("CarryStatus", func() {
		var owner device.Device
		BeforeEach(func(ctx SpecContext) {
			owner = device.Device{
				Key:      "successor",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev2",
				Name:     "Successor",
				Make:     "NI",
				Model:    "NI 9205",
			}
			Expect(
				gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &owner),
			).To(Succeed())
			// A v0.62 Core gave each device an unknown status.
			for _, d := range []device.Device{dev, owner} {
				Expect(stat.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
					Key:     d.Key + "-status",
					Owner:   new(d.ResourceID()),
					Name:    d.Name,
					Variant: status.VariantDisabled,
					Message: "Device status unknown",
				})).To(Succeed())
			}
		})

		It("Should copy the status of a device onto the owner's status", func(
			ctx SpecContext,
		) {
			prev := legacydevicev2.Status{
				Owner:       new(dev.ResourceID()),
				Name:        dev.Name,
				Time:        telem.TimeStamp(42),
				Variant:     status.VariantSuccess,
				Message:     "Device present",
				Description: "Found on the last scan.",
			}
			Expect(
				stat.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny())),
			).To(Succeed())
			Expect(device.CarryStatus[legacydevicev2.StatusDetails](
				ctx, tx, stat, dev.Key, owner.ResourceID(),
			)).To(Succeed())
			var got legacydevicev2.Status
			Expect(stat.NewRetrieve[legacydevicev2.StatusDetails]().
				Where(status.MatchOwners[legacydevicev2.StatusDetails](owner.ResourceID())).
				Entry(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got.Variant).To(Equal(status.VariantSuccess))
			Expect(got.Message).To(Equal("Device present"))
			Expect(got.Description).To(Equal("Found on the last scan."))
			Expect(got.Time).To(Equal(telem.TimeStamp(42)))
			Expect(got.Name).To(Equal(owner.Name))
		})

		It("Should leave the owner's status when the device holds none", func(
			ctx SpecContext,
		) {
			Expect(stat.NewWriter(tx).DeleteOwned(ctx, dev.ResourceID())).To(Succeed())
			var before legacydevicev2.Status
			Expect(stat.NewRetrieve[legacydevicev2.StatusDetails]().
				Where(status.MatchOwners[legacydevicev2.StatusDetails](owner.ResourceID())).
				Entry(&before).
				Exec(ctx, tx)).To(Succeed())
			Expect(device.CarryStatus[legacydevicev2.StatusDetails](
				ctx, tx, stat, dev.Key, owner.ResourceID(),
			)).To(Succeed())
			var after legacydevicev2.Status
			Expect(stat.NewRetrieve[legacydevicev2.StatusDetails]().
				Where(status.MatchOwners[legacydevicev2.StatusDetails](owner.ResourceID())).
				Entry(&after).
				Exec(ctx, tx)).To(Succeed())
			Expect(after).To(Equal(before))
		})

		It("Should return not found when the owner holds no status", func(
			ctx SpecContext,
		) {
			Expect(device.CarryStatus[legacydevicev2.StatusDetails](
				ctx,
				tx,
				stat,
				dev.Key,
				resource.ID{Type: resource.TypeNIDevice, Key: "missing"},
			)).To(MatchError(query.ErrNotFound))
		})
	})
})
