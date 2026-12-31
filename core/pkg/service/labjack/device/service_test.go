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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat    *status.Service
		rackSvc *rack.Service
		svc     *device.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		stat = env.Status
		rackSvc = env.Rack
		rackKey = rackSvc.EmbeddedKey
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
	})

	var serial uint32
	nextSerial := func() uint32 {
		serial++
		return serial
	}
	newDevice := func() device.Device {
		return device.Device{
			Rack:       rackKey,
			Name:       "LJ",
			Serial:     nextSerial(),
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
	}
	create := func(ctx context.Context) device.Device {
		GinkgoHelper()
		d := device.Device{
			Rack:       rackKey,
			Name:       "T7 " + uuid.New().String(),
			Serial:     nextSerial(),
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return d
	}
	retrieve := func(ctx context.Context, key device.Key) device.Device {
		GinkgoHelper()
		var d device.Device
		Expect(svc.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, tx)).To(Succeed())
		return d
	}
	retrieveStatus := func(ctx context.Context, key device.Key) device.Status {
		GinkgoHelper()
		var s device.Status
		Expect(stat.NewRetrieve[device.StatusDetails]().
			Where(status.MatchOwners[device.StatusDetails](device.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}

	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[device.Key, *device.Device] {
		return svctestutil.Handles[device.Key, *device.Device]{
			Tx: tx,
			New: func(name string, h handle.Handle) *device.Device {
				r := newDevice()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *device.Device) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *device.Device, rename bool) error {
				return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *device.Device) error {
				return svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			Set: func(
				ctx context.Context,
				key device.Key,
				field string,
				value any,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, device.NewSetAction(
					device.SetPayload{Path: []string{field}, Value: value},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*device.Device, error) {
				match, err := device.MatchWhere(device.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []device.Device
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
			Rack:        rackSvc.EmbeddedKey,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*hardware.Config)) {
				cfg := hardware.Config{DB: db, Status: stat}
				unset(&cfg)
				Expect(device.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *hardware.Config) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.Config) { c.Status = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := hardware.Config{DB: db}.Override(
				hardware.Config{Status: stat},
			)
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[device.Key]{
				Keys: []device.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key and store the device", func(ctx SpecContext) {
			d := create(ctx)
			Expect(d.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, d.Key).Serial).To(Equal(d.Serial))
		})

		It("Should refuse a device whose key exists", func(ctx SpecContext) {
			d := create(ctx)
			d.Name = "Replaced"
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, d.Key).Name).ToNot(Equal("Replaced"))
		})

		It("Should keep a key the caller sets", func(ctx SpecContext) {
			key := uuid.New()
			d := device.Device{
				Key:        key,
				Rack:       rackKey,
				Name:       "T7-0001",
				Serial:     470010001,
				Connection: device.ConnectionUSB,
				Model:      device.ModelT7,
			}
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			Expect(d.Key).To(Equal(key))
		})

		DescribeTable(
			"Should reject an invalid device",
			func(ctx SpecContext, change func(*device.Device), message string) {
				d := device.Device{
					Rack:       rackKey,
					Name:       "T7-0001",
					Serial:     470010001,
					Connection: device.ConnectionUSB,
					Model:      device.ModelT7,
				}
				change(&d)
				Expect(svc.NewWriter(tx).Create(ctx, &d)).
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"no name",
				func(d *device.Device) { d.Name = "" },
				"name: required",
			),
			Entry(
				"no serial",
				func(d *device.Device) { d.Serial = 0 },
				"serial: must be non-zero",
			),
			Entry(
				"no model",
				func(d *device.Device) { d.Model = "" },
				"model",
			),
			Entry(
				"unknown connection",
				func(d *device.Device) { d.Connection = "LJM_ctTCP" },
				"invalid connection",
			),
		)

		It("Should write a pending status", func(ctx SpecContext) {
			d := create(ctx)
			s := retrieveStatus(ctx, d.Key)
			Expect(s.Name).To(Equal(d.Name))
			Expect(s.Variant).To(Equal(status.VariantInfo))
			Expect(s.Message).To(Equal("Waiting for the Driver"))
			Expect(
				s.Details,
			).To(Equal(device.StatusDetails{Rack: rackKey, Device: d.Key}))
		})

		It("Should refuse a device on a rack that does not exist", func(
			ctx SpecContext,
		) {
			missing := rack.NewKey(1, 999)
			d := device.Device{
				Rack:       missing,
				Name:       "T7-0001",
				Serial:     470010001,
				Connection: device.ConnectionUSB,
				Model:      device.ModelT7,
			}
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(MatchError(fmt.Sprintf(
				"rack: rack %d does not exist: validation error",
				missing,
			)))
		})
	})

	Describe("Apply", func() {
		set := func(path string, value any) device.Action {
			return device.NewSetAction(device.SetPayload{
				Path:  []string{path},
				Value: value,
			})
		}
		configuration := []device.Action{
			set("name", "Renamed"),
			set("identifier", "dev1"),
		}
		identity := func(
			d device.Device,
			change func(*device.Device),
		) []device.Action {
			change(&d)
			return []device.Action{
				set("rack", d.Rack),
				set("serial", d.Serial),
				set("connection", d.Connection),
				set("model", d.Model),
			}
		}

		It("Should write the configuration and keep the identity", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				configuration...,
			)).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Identifier).To(Equal("dev1"))
			Expect(got.Rack).To(Equal(d.Rack))
			Expect(got.Serial).To(Equal(d.Serial))
			Expect(got.Connection).To(Equal(d.Connection))
		})

		It("Should write the identity and keep the configuration", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("identifier", "dev1"))).
				To(Succeed())
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, identity(
				d,
				func(i *device.Device) {
					i.Rack = other.Key
					i.Serial = d.Serial + 1000
					i.Connection = device.ConnectionWifi
				},
			)...)).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Rack).To(Equal(other.Key))
			Expect(got.Serial).To(Equal(d.Serial + 1000))
			Expect(got.Connection).To(Equal(device.ConnectionWifi))
			Expect(got.Name).To(Equal(d.Name))
			Expect(got.Identifier).To(Equal("dev1"))
			Expect(retrieveStatus(ctx, d.Key).Details.Rack).To(Equal(other.Key))
		})

		It("Should refuse a move to a missing rack", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, identity(
				d,
				func(i *device.Device) { i.Rack = rackKey + 1000 },
			)...)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
			Expect(retrieve(ctx, d.Key).Rack).To(Equal(rackKey))
		})

		It("Should rename the status with the device", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				configuration...,
			)).To(Succeed())
			Expect(retrieveStatus(ctx, d.Key).Name).To(Equal("Renamed"))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(stat.NewWriter(tx).DeleteOwned(
				ctx,
				device.ResourceID(d.Key),
			)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				configuration...,
			)).To(Succeed())
			s := retrieveStatus(ctx, d.Key)
			Expect(s.Name).To(Equal("Renamed"))
			Expect(s.Variant).To(Equal(status.VariantInfo))
			Expect(s.Message).To(Equal("Waiting for the Driver"))
			Expect(
				s.Details,
			).To(Equal(device.StatusDetails{Rack: rackKey, Device: d.Key}))
		})

		It("Should reject an invalid configuration", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("name", ""))).
				To(MatchError(ContainSubstring("name: required")))
		})

		It("Should refuse a different model", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("model", device.ModelT4))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("model: cannot change from t7 to t4")),
				))
			Expect(retrieve(ctx, d.Key).Model).To(Equal(device.ModelT7))
		})

		It("Should clear an optional field with a remove", func(ctx SpecContext) {
			d := create(ctx)
			g := group.Group{
				Key:    uuid.New(),
				Name:   "Pumps",
				Parent: new(d.Rack.ResourceID()),
				Scope:  resource.TypeDevice,
			}
			Expect(gorp.NewCreate[group.Key, *group.Group]().
				Entry(&g).
				Exec(ctx, tx)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("group", g.Key))).
				To(Succeed())
			Expect(retrieve(ctx, d.Key).Group).To(HaveValue(Equal(g.Key)))
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				device.NewRemoveAction(device.RemovePayload{Key: "group"}),
			)).To(Succeed())
			Expect(retrieve(ctx, d.Key).Group).To(BeNil())
		})

		It("Should refuse an action of an unknown type", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, device.Action{Type: "update"})).
				To(MatchError(ContainSubstring("update")))
		})

		It("Should refuse an action with no payload", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				device.Action{Type: device.ActionTypeSet},
			)).To(MatchError(ContainSubstring("missing payload")))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				d.Key,
				device.NewCreateAction(device.CreatePayload{Device: d}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should reject a path that is not a device field", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("key", uuid.New()))).
				To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing device", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				uuid.New(),
				configuration...,
			)).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should remove the device and its status", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, d.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(device.MatchKeys(d.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var s device.Status
			Expect(stat.NewRetrieve[device.StatusDetails]().
				Where(status.MatchOwners[device.StatusDetails](device.ResourceID(d.Key))).
				Entry(&s).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a device from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			d := device.Device{
				Rack:       other.Key,
				Name:       "T7-0002",
				Serial:     nextSerial(),
				Connection: device.ConnectionUSB,
				Model:      device.ModelT7,
			}
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("labjack_device")))
		})

		It("Should succeed for a missing device", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Retrieve", func() {
		It("Should match devices by serial", func(ctx SpecContext) {
			d := create(ctx)
			create(ctx)
			var got []device.Device
			Expect(svc.NewRetrieve().
				Where(device.MatchSerials(d.Serial)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(d.Key))
		})
	})

	Describe("ResourceID", func() {
		It("Should name a device by its key under the LabJack device type", func() {
			key := uuid.New()
			Expect(device.ResourceID(key)).To(Equal(resource.ID{
				Type: resource.TypeLabjackDevice,
				Key:  key.String(),
			}))
		})

		It("Should match the ID of a stored device", func(ctx SpecContext) {
			d := create(ctx)
			Expect(device.ResourceID(d.Key)).To(Equal(d.ResourceID()))
		})
	})

	Describe("Resources", func() {
		It("Should name each device by its name", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{d.ResourceID()})).
				To(Equal([]resource.Resource{{ID: d.ResourceID(), Name: d.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeLabjackDevice,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should find a device by its name", func(ctx SpecContext) {
			d := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: d.Name, Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(d.ResourceID()))
		})
	})

	racktestutil.DescribeGroups(
		"device",
		func() racktestutil.Groups[device.Key, device.Action] {
			return racktestutil.Groups[device.Key, device.Action]{
				Tx:    tx,
				Racks: rackSvc,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (device.Key, rack.Key, error) {
					e := newDevice()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return device.Key{}, 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) device.Action {
					return device.NewSetAction(
						device.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key device.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})
