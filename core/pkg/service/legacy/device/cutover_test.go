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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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

	Describe("Drop", func() {
		It("Should log a warning that names the device and leave it in place", func(
			ctx SpecContext,
		) {
			core, logs := observer.New(zap.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			device.Drop(
				alamos.New("drop", alamos.WithLogger(logger)),
				dev,
				"bad properties",
			)
			entries := logs.FilterMessage(
				"dropped a legacy device that cannot move to its typed table",
			).All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(Equal(map[string]any{
				"key":    dev.Key,
				"name":   dev.Name,
				"make":   dev.Make,
				"reason": "bad properties",
			}))
			Expect(tx.Get([]byte("sy_device_quarantine/" + dev.Key))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device](dev.Key)).
				Exists(ctx, tx)).To(BeTrue())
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
