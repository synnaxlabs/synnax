// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		rackSvc *rack.Service
		svc     *device.Service
		stat    *status.Service
		tx      gorp.Tx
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
	})
	// store writes d as a release before typed devices stored it.
	store := func(ctx SpecContext, d device.Device) device.Device {
		GinkgoHelper()
		Expect(gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &d)).
			To(Succeed())
		return d
	}
	newDevice := func(key string, r rack.Key) device.Device {
		return device.Device{
			Key:      key,
			Rack:     r,
			Location: key,
			Name:     key,
			Make:     "Test Make",
			Model:    "Test Model",
		}
	}
	exists := func(ctx SpecContext, key device.Key) bool {
		GinkgoHelper()
		return MustSucceed(svc.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](key)).
			Exists(ctx, tx))
	}

	Describe("NewRetrieve", func() {
		It("Should retrieve the devices of a make on a rack", func(ctx SpecContext) {
			r := rack.Rack{Name: "Other Rack"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			first := store(ctx, newDevice("first", rackSvc.EmbeddedKey))
			store(ctx, newDevice("elsewhere", r.Key))
			other := newDevice("other-make", rackSvc.EmbeddedKey)
			other.Make = "Other Make"
			store(ctx, other)
			var res []device.Device
			Expect(gorp.BindValues(
				svc.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](
						func(_ gorp.Context, d *device.Device) (bool, error) {
							return d.Make == "Test Make" &&
								d.Rack == rackSvc.EmbeddedKey, nil
						},
					)),
				&res,
			).Exec(ctx, tx)).To(Succeed())
			Expect(res).To(ConsistOf(HaveField("Key", first.Key)))
		})
	})

	Describe("RetrieveMake", func() {
		It("Should retrieve the devices of a make in any case", func(ctx SpecContext) {
			upper := newDevice("upper", rackSvc.EmbeddedKey)
			upper.Make = "NI"
			store(ctx, upper)
			lower := newDevice("lower", rackSvc.EmbeddedKey)
			lower.Make = "ni"
			store(ctx, lower)
			store(ctx, newDevice("other", rackSvc.EmbeddedKey))
			Expect(svc.RetrieveMake(ctx, tx, "ni")).To(ConsistOf(
				HaveField("Key", upper.Key),
				HaveField("Key", lower.Key),
			))
		})

		It("Should return no devices when no device has the make",
			func(ctx SpecContext) {
				store(ctx, newDevice("other", rackSvc.EmbeddedKey))
				Expect(svc.RetrieveMake(ctx, tx, "NI")).To(BeEmpty())
			},
		)
	})

	Describe("Delete", func() {
		It("Should delete a device and the status it owns", func(ctx SpecContext) {
			d := store(ctx, newDevice("deleted", rackSvc.EmbeddedKey))
			Expect(stat.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
				Key:     "deleted-status",
				Owner:   new(d.ResourceID()),
				Name:    d.Name,
				Variant: status.VariantSuccess,
			})).To(Succeed())
			Expect(svc.Delete(ctx, tx, d.Key)).To(Succeed())
			Expect(exists(ctx, d.Key)).To(BeFalse())
			Expect(stat.NewRetrieve[any]().
				Where(status.MatchOwners[any](d.ResourceID())).
				Entry(new(status.Status[any])).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should delete the devices that a deleted device holds, with their statuses",
			func(ctx SpecContext) {
				chassis := store(ctx, newDevice("chassis", rackSvc.EmbeddedKey))
				module := newDevice("module", rackSvc.EmbeddedKey)
				module.Parent = &chassis.Key
				store(ctx, module)
				other := store(ctx, newDevice("other", rackSvc.EmbeddedKey))
				for _, d := range []device.Device{module, other} {
					Expect(stat.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
						Key:     d.Key + "-status",
						Owner:   new(d.ResourceID()),
						Name:    d.Name,
						Variant: status.VariantSuccess,
					})).To(Succeed())
				}
				Expect(svc.Delete(ctx, tx, chassis.Key)).To(Succeed())
				Expect(exists(ctx, module.Key)).To(BeFalse())
				Expect(stat.NewRetrieve[any]().
					Where(status.MatchOwners[any](module.ResourceID())).
					Entry(new(status.Status[any])).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
				Expect(stat.NewRetrieve[any]().
					Where(status.MatchOwners[any](other.ResourceID())).
					Entry(new(status.Status[any])).
					Exec(ctx, tx)).To(Succeed())
			},
		)

		It("Should delete the devices held through another held device",
			func(ctx SpecContext) {
				chassis := store(ctx, newDevice("chassis", rackSvc.EmbeddedKey))
				module := newDevice("module", rackSvc.EmbeddedKey)
				module.Parent = &chassis.Key
				store(ctx, module)
				channel := newDevice("channel", rackSvc.EmbeddedKey)
				channel.Parent = &module.Key
				store(ctx, channel)
				Expect(stat.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
					Key:     "channel-status",
					Owner:   new(channel.ResourceID()),
					Name:    channel.Name,
					Variant: status.VariantSuccess,
				})).To(Succeed())
				Expect(svc.Delete(ctx, tx, chassis.Key)).To(Succeed())
				Expect(exists(ctx, channel.Key)).To(BeFalse())
				Expect(stat.NewRetrieve[any]().
					Where(status.MatchOwners[any](channel.ResourceID())).
					Entry(new(status.Status[any])).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			},
		)

		It("Should fail when the transaction is closed", func(ctx SpecContext) {
			Expect(tx.Close()).To(Succeed())
			Expect(svc.Delete(ctx, tx, "any")).
				To(MatchError(ContainSubstring("the transaction has ended")))
		})

		It("Should do nothing for a key that names no device", func(ctx SpecContext) {
			Expect(svc.Delete(ctx, tx, "missing")).To(Succeed())
		})
	})

	Describe("Move", func() {
		It("Should move and delete each device, then report the renames",
			func(ctx SpecContext) {
				first := store(ctx, newDevice("first", rackSvc.EmbeddedKey))
				second := store(ctx, newDevice("second", rackSvc.EmbeddedKey))
				var moved []device.Key
				Expect(svc.Move(
					ctx, tx, alamos.Instrumentation{}, stat,
					[]device.Device{first, second},
					func(d device.Device, renames *device.Renames) error {
						Expect(exists(ctx, d.Key)).To(BeTrue())
						moved = append(moved, d.Key)
						renames.Add(d.ResourceID(), d.Name, d.Name+" (1)")
						return nil
					},
				)).To(Succeed())
				Expect(moved).To(Equal([]device.Key{first.Key, second.Key}))
				Expect(exists(ctx, first.Key)).To(BeFalse())
				Expect(exists(ctx, second.Key)).To(BeFalse())
				var sent []status.Status[any]
				Expect(stat.NewRetrieve[any]().Entries(&sent).Exec(ctx, tx)).
					To(Succeed())
				Expect(sent).To(ContainElement(SatisfyAll(
					HaveField("Message", "Renamed records with taken names"),
					HaveField("Description", HaveSuffix(
						"\n- device `first` is now `first (1)`"+
							"\n- device `second` is now `second (1)`",
					)),
				)))
			},
		)

		It("Should stop at the first failed move and keep that device",
			func(ctx SpecContext) {
				first := store(ctx, newDevice("first", rackSvc.EmbeddedKey))
				second := store(ctx, newDevice("second", rackSvc.EmbeddedKey))
				var moved []device.Key
				Expect(svc.Move(
					ctx, tx, alamos.Instrumentation{}, stat,
					[]device.Device{first, second},
					func(d device.Device, _ *device.Renames) error {
						moved = append(moved, d.Key)
						return errors.New("move failed")
					},
				)).To(MatchError("move failed"))
				Expect(moved).To(Equal([]device.Key{first.Key}))
				Expect(exists(ctx, first.Key)).To(BeTrue())
				Expect(exists(ctx, second.Key)).To(BeTrue())
			},
		)
	})

	It("Should refuse to open the device table twice", func(ctx SpecContext) {
		Expect(device.OpenService(ctx, device.ServiceConfig{DB: db, Status: stat})).
			Error().To(MatchError(ContainSubstring(`table "device" is already open`)))
	})

	It("Should refuse a configuration with no database", func(ctx SpecContext) {
		Expect(device.OpenService(ctx, device.ServiceConfig{Status: stat})).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})

	It("Should refuse to delete a rack that holds a device", func(ctx SpecContext) {
		r := rack.Rack{Name: "Held Rack"}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		d := store(ctx, newDevice("rack-held-device", r.Key))
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"cannot delete rack %d because device rack-held-device references "+
					"it through rack",
				r.Key,
			))),
		))
		Expect(svc.Delete(ctx, tx, d.Key)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(Succeed())
	})
})
