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
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Device", func() {
	var (
		groupSvc *group.Service
		rackSvc  *rack.Service
		svc      *device.Service
		stat     *status.Service
		tx       gorp.Tx
		w        device.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		groupSvc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: channeltestutil.NameRules(),
			DB:        db,
		}))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: db,
		}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
			DB: db,
		}))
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
		w = svc.NewWriter(tx)
	})
	create := func(ctx context.Context, d *device.Device) error {
		return gorp.NewCreate[device.Key, device.Device]().Entry(d).Exec(ctx, tx)
	}
	Describe("Parent", func() {
		It("Should find the devices that a device holds", func(ctx SpecContext) {
			chassis := createChassis(ctx, tx, rackSvc.EmbeddedKey)
			module := device.Device{
				Key:      "pd-module-1",
				Rack:     rackSvc.EmbeddedKey,
				Location: "slot-1",
				Name:     "Module 1",
				Make:     "Test Make",
				Model:    "Test Model",
				Parent:   chassis,
			}
			Expect(create(ctx, &module)).To(Succeed())
			var held []device.Device
			Expect(svc.NewRetrieve().
				Where(device.MatchParents(*chassis)).
				Entries(&held).
				Exec(ctx, tx)).To(Succeed())
			Expect(held).To(HaveLen(1))
			Expect(held[0].Key).To(Equal(module.Key))
			Expect(*held[0].Parent).To(Equal(*chassis))
		})

		It("Should filter devices by whether they are nested", func(ctx SpecContext) {
			chassis := createChassis(ctx, tx, rackSvc.EmbeddedKey)
			module := device.Device{
				Key:      "pd-nested-module",
				Rack:     rackSvc.EmbeddedKey,
				Location: "slot-1",
				Name:     "Nested Module",
				Make:     "Test Make",
				Model:    "Test Model",
				Parent:   chassis,
			}
			Expect(create(ctx, &module)).To(Succeed())
			var nested, top []device.Device
			Expect(svc.NewRetrieve().
				Where(device.And(
					device.MatchRacks(rackSvc.EmbeddedKey),
					device.MatchHasParent(true),
				)).
				Entries(&nested).
				Exec(ctx, tx)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(device.And(
					device.MatchRacks(rackSvc.EmbeddedKey),
					device.MatchHasParent(false),
				)).
				Entries(&top).
				Exec(ctx, tx)).To(Succeed())
			Expect(nested).To(HaveLen(1))
			Expect(nested[0].Key).To(Equal(module.Key))
			Expect(top).To(HaveLen(1))
			Expect(top[0].Key).To(Equal(*chassis))
		})

		It("Should refuse a parent that does not exist", func(ctx SpecContext) {
			missing := device.Key("pd-missing-chassis")
			module := device.Device{
				Key:      "pd-orphan-module",
				Rack:     rackSvc.EmbeddedKey,
				Location: "slot-1",
				Name:     "Orphan Module",
				Make:     "Test Make",
				Model:    "Test Model",
				Parent:   &missing,
			}
			Expect(create(ctx, &module)).
				To(MatchError(
					"parent: device pd-missing-chassis does not exist: validation error",
				))
		})

		It("Should delete the devices a deleted device holds", func(ctx SpecContext) {
			chassis := createChassis(ctx, tx, rackSvc.EmbeddedKey)
			module := device.Device{
				Key:      "pd-cascade-module",
				Rack:     rackSvc.EmbeddedKey,
				Location: "slot-1",
				Name:     "Cascade Module",
				Make:     "Test Make",
				Model:    "Test Model",
				Parent:   chassis,
			}
			Expect(create(ctx, &module)).To(Succeed())
			Expect(w.Delete(ctx, *chassis)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(device.MatchKeys(*chassis, module.Key)).
				Exists(ctx, tx)).To(BeFalse())
		})
	})
	Describe("Rack", func() {
		It(
			"Should refuse a device on a rack that does not exist",
			func(ctx SpecContext) {
				d := device.Device{
					Key:      "missing-rack-device",
					Rack:     rack.NewKey(1, 999),
					Location: "loc",
					Name:     "Device",
					Make:     "Test Make",
					Model:    "Test Model",
				}
				Expect(create(ctx, &d)).To(MatchError(fmt.Sprintf(
					"rack: rack %d does not exist: validation error",
					rack.NewKey(1, 999),
				)))
			},
		)

		It("Should refuse to delete a rack that holds a device", func(ctx SpecContext) {
			r := rack.Rack{Name: "Held Rack"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			d := device.Device{
				Key:      "rack-held-device",
				Rack:     r.Key,
				Location: "loc",
				Name:     "Held Device",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d)).To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(fmt.Sprintf(
					"cannot delete rack %d because device rack-held-device references "+
						"it through rack",
					r.Key,
				))),
			))
			Expect(rackSvc.NewRetrieve().
				Where(rack.MatchKeys(r.Key)).
				Exists(ctx, tx)).To(BeTrue())
			Expect(w.Delete(ctx, d.Key)).To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(Succeed())
		})
	})
	Describe("Retrieve", func() {
		It("Should retrieve devices by their group", func(ctx SpecContext) {
			g := group.Group{
				Name:   "Pumps",
				Parent: new(rackSvc.EmbeddedKey.ResourceID()),
			}
			Expect(groupSvc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
			grouped := device.Device{
				Key:      "grouped-device",
				Rack:     rackSvc.EmbeddedKey,
				Location: "loc",
				Name:     "Grouped",
				Make:     "Test Make",
				Model:    "Test Model",
				Group:    &g.Key,
			}
			Expect(create(ctx, &grouped)).To(Succeed())
			var res []device.Device
			Expect(svc.NewRetrieve().
				Where(device.MatchGroups(g.Key)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res).To(HaveLen(1))
			Expect(res[0].Key).To(Equal(grouped.Key))
			Expect(svc.NewRetrieve().
				Where(device.And(
					device.MatchKeys(grouped.Key),
					device.MatchHasGroup(false),
				)).
				Exists(ctx, tx)).To(BeFalse())
		})

		It("Should correctly retrieve a device", func(ctx SpecContext) {
			d := device.Device{
				Key:      "device4",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev4",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d)).To(Succeed())
			var res device.Device
			Expect(
				svc.NewRetrieve().
					Where(device.MatchKeys(d.Key)).
					Entry(&res).
					Exec(ctx, tx),
			).
				To(Succeed())
			Expect(res.Key).To(Equal(d.Key))
		})
		It("Should retrieve devices by their model", func(ctx SpecContext) {
			d1 := device.Device{
				Key:      "device5",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev5",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "A",
			}
			d2a := device.Device{
				Key:      "device6",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev6",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "B",
			}
			d2b := device.Device{
				Key:      "device7",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev7",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "B",
			}
			Expect(create(ctx, &d1)).To(Succeed())
			Expect(create(ctx, &d2a)).To(Succeed())
			Expect(create(ctx, &d2b)).To(Succeed())
			// Clear fields populated by Create that aren't stored in Gorp.
			d2a.Status, d2a.Parent = nil, nil
			d2b.Status, d2b.Parent = nil, nil
			// A stored device reads back with an allocated, empty Properties.
			d2a.Properties = msgpack.EncodedJSON{}
			d2b.Properties = msgpack.EncodedJSON{}
			var res []device.Device
			Expect(
				svc.NewRetrieve().
					Where(device.MatchModels("B")).
					Entries(&res).
					Exec(ctx, tx),
			).
				To(Succeed())
			Expect(res).To(ConsistOf(d2a, d2b))
		})
		It("Should retrieve devices by their make", func(ctx SpecContext) {
			d1 := device.Device{
				Key:      "device8",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev8",
				Name:     "Fish",
				Make:     "A",
				Model:    "Test Model",
			}
			d2a := device.Device{
				Key:      "device9",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev9",
				Name:     "Fish",
				Make:     "B",
				Model:    "Test Model",
			}
			d2b := device.Device{
				Key:      "device10",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev10",
				Name:     "Fish",
				Make:     "B",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d1)).To(Succeed())
			Expect(create(ctx, &d2a)).To(Succeed())
			Expect(create(ctx, &d2b)).To(Succeed())
			d2a.Status, d2a.Parent = nil, nil
			d2b.Status, d2b.Parent = nil, nil
			// A stored device reads back with an allocated, empty Properties.
			d2a.Properties = msgpack.EncodedJSON{}
			d2b.Properties = msgpack.EncodedJSON{}
			var res []device.Device
			Expect(
				svc.NewRetrieve().
					Where(device.MatchMakes("B")).
					Entries(&res).
					Exec(ctx, tx),
			).
				To(Succeed())
			Expect(res).To(ConsistOf(d2a, d2b))
		})
		It("Should retrieve devices by their location", func(ctx SpecContext) {
			d1 := device.Device{
				Key:      "device11",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev11",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			d2a := device.Device{
				Key:      "device12",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev12",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			d2b := device.Device{
				Key:      "device13",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev13",
				Name:     "Fish",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d1)).To(Succeed())
			Expect(create(ctx, &d2a)).To(Succeed())
			Expect(create(ctx, &d2b)).To(Succeed())
			d2a.Status, d2a.Parent = nil, nil
			// A stored device reads back with an allocated, empty Properties.
			d2a.Properties = msgpack.EncodedJSON{}
			var res []device.Device
			Expect(
				svc.NewRetrieve().
					Where(device.MatchLocations("dev12")).
					Entries(&res).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(ConsistOf(d2a))
		})
	})
	Describe("Delete", func() {
		It(
			"Should correctly delete a device and its associated status",
			func(ctx SpecContext) {
				d := device.Device{
					Key:      "device14",
					Rack:     rackSvc.EmbeddedKey,
					Location: "dev14",
					Name:     "Fish",
					Make:     "Test Make",
					Model:    "Test Model",
				}
				Expect(create(ctx, &d)).To(Succeed())
				Expect(stat.NewWriter(tx).Set(ctx, &device.Status{
					Owner:   new(d.ResourceID()),
					Name:    d.Name,
					Time:    telem.Now(),
					Variant: status.VariantSuccess,
				})).To(Succeed())
				Expect(w.Delete(ctx, d.Key)).To(Succeed())
				var res device.Device
				Expect(
					svc.NewRetrieve().
						Where(device.MatchKeys(d.Key)).
						Entry(&res).
						Exec(ctx, tx),
				).
					To(MatchError(query.ErrNotFound))
				Expect(stat.NewRetrieve[any]().
					Where(status.MatchOwners[any](d.ResourceID())).
					Entry(new(status.Status[any])).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			},
		)
	})
	Describe("Search", func() {
		createNamed := func(ctx SpecContext, key, name string) resource.ID {
			GinkgoHelper()
			d := device.Device{
				Key:      key,
				Rack:     rackSvc.EmbeddedKey,
				Name:     name,
				Make:     "acme",
				Model:    "usb6000",
				Location: "bay7",
			}
			Expect(create(ctx, &d)).To(Succeed())
			return device.ResourceID(d.Key)
		}

		It(
			"Should return the matching devices, closest match first",
			func(ctx SpecContext) {
				a := createNamed(ctx, "a", "turbopump test")
				b := createNamed(ctx, "b", "turbopump")
				q := search.Query[resource.ID]{Term: "turbopump"}
				Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
					To(Equal([]resource.ID{b, a}))
				q.Limit = 1
				Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
					To(Equal([]resource.ID{b}))
			},
		)

		DescribeTable("Should match a device by its",
			func(ctx SpecContext, term string) {
				id := createNamed(ctx, "igniter", "igniter")
				q := search.Query[resource.ID]{Term: term}
				Expect(MustSucceed(svc.Resources().Search(ctx, tx, q)).Keys).
					To(Equal([]resource.ID{id}))
			},
			Entry("name", "igniter"),
			Entry("make", "acme"),
			Entry("model", "usb6000"),
			Entry("location", "bay7"),
		)

		It(
			"Should not match a staged device outside its transaction",
			func(ctx SpecContext) {
				createNamed(ctx, "injector", "injector")
				q := search.Query[resource.ID]{Term: "injector"}
				Expect(
					MustSucceed(svc.Resources().Search(ctx, db, q)).Keys,
				).To(BeEmpty())
			},
		)
	})
	Describe("Resources", func() {
		It("Should name each device by its name", func(ctx SpecContext) {
			d := device.Device{
				Key:      "resource-device",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev1",
				Name:     "Dog",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d)).To(Succeed())
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{d.ResourceID()})).
				To(Equal([]resource.Resource{{ID: d.ResourceID(), Name: d.Name}}))
		})

		It("Should leave out an ID that names no device", func(ctx SpecContext) {
			d := device.Device{
				Key:      "present-device",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev1",
				Name:     "Cat",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d)).To(Succeed())
			Expect(svc.Resources().Retrieve(
				ctx,
				tx,
				[]resource.ID{device.ResourceID("missing-device"), d.ResourceID()},
			)).To(Equal([]resource.Resource{{ID: d.ResourceID(), Name: d.Name}}))
		})

		It("Should list each device by its name", func(ctx SpecContext) {
			d := device.Device{
				Key:      "listed-device",
				Rack:     rackSvc.EmbeddedKey,
				Location: "dev1",
				Name:     "Bird",
				Make:     "Test Make",
				Model:    "Test Model",
			}
			Expect(create(ctx, &d)).To(Succeed())
			Expect(svc.Resources().List(ctx, tx, 10000, nil)).To(ContainElement(
				resource.Resource{ID: d.ResourceID(), Name: d.Name},
			))
		})
	})
})

// createChassis creates a device on rackKey and returns its key.
func createChassis(ctx context.Context, tx gorp.Tx, rackKey rack.Key) *device.Key {
	GinkgoHelper()
	d := device.Device{
		Key:      uuid.New().String(),
		Rack:     rackKey,
		Location: "slot-0",
		Name:     "Chassis",
		Make:     "Test Make",
		Model:    "Test Model",
	}
	Expect(gorp.NewCreate[device.Key, device.Device]().Entry(&d).Exec(ctx, tx)).
		To(Succeed())
	return &d.Key
}
