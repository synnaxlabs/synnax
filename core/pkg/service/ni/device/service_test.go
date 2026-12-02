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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat       *status.Service
		rackSvc    *rack.Service
		chassisSvc *chassis.Service
		channelSvc *channel.Service
		svc        *device.Service
		tx         gorp.Tx
		rackKey    rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(
			group.OpenService(
				ctx,
				group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
			),
		)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		rackKey = rackSvc.EmbeddedKey
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  stat,
		}))
		chassisSvc = MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
	})

	newDevice := func() device.Device {
		return device.Device{
			Rack:         rackKey,
			Name:         "PXI-6255",
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
		}
	}
	create := func(ctx context.Context) device.Device {
		GinkgoHelper()
		d := newDevice()
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return d
	}
	createChannels := func(ctx context.Context, count int) channel.Keys {
		GinkgoHelper()
		channels := make([]channel.Channel, count)
		for i := range channels {
			channels[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		Expect(channelSvc.NewWriter(tx).CreateMany(ctx, &channels)).To(Succeed())
		return channel.KeysFromChannels(channels)
	}
	createChassis := func(ctx context.Context) chassis.Key {
		GinkgoHelper()
		c := chassis.Chassis{
			Rack:         rackKey,
			Name:         "PXIe-1071",
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
		}
		Expect(chassisSvc.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		return c.Key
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

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*device.ServiceConfig)) {
				cfg := device.ServiceConfig{DB: db, Status: stat}
				unset(&cfg)
				Expect(device.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *device.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *device.ServiceConfig) { c.Status = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := device.ServiceConfig{DB: db}.Override(
				device.ServiceConfig{Status: stat},
			)
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Create", func() {
		It("Should mint a key and store the device", func(ctx SpecContext) {
			d := create(ctx)
			Expect(d.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, d.Key).Serial).To(Equal(d.Serial))
		})

		It("Should keep a key the caller sets", func(ctx SpecContext) {
			key := uuid.New()
			d := newDevice()
			d.Key = key
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			Expect(d.Key).To(Equal(key))
		})

		DescribeTable("Should reject a device without a required field",
			func(ctx SpecContext, field string, unset func(*device.Device)) {
				d := newDevice()
				unset(&d)
				Expect(svc.NewWriter(tx).Create(ctx, &d)).
					To(MatchError(ContainSubstring(field + ": required")))
			},
			Entry("name", "name", func(d *device.Device) { d.Name = "" }),
			Entry("resource name", "resource_name", func(d *device.Device) {
				d.ResourceName = ""
			}),
			Entry("model", "model", func(d *device.Device) { d.Model = "" }),
		)

		It("Should store a simulated device without a serial", func(ctx SpecContext) {
			d := newDevice()
			d.Serial = nil
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			var got device.Device
			Expect(svc.NewRetrieve().
				Where(device.MatchResourceNames(d.ResourceName)).
				Entry(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got.Key).To(Equal(d.Key))
			Expect(got.Serial).To(BeNil())
		})

		It("Should refuse a device in a chassis that does not exist", func(
			ctx SpecContext,
		) {
			missing := uuid.New()
			d := newDevice()
			d.Chassis = &missing
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(MatchError(fmt.Sprintf(
				"chassis: ni_chassis %s does not exist: validation error",
				missing,
			)))
		})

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

		It("Should refuse a device whose key exists", func(ctx SpecContext) {
			d := create(ctx)
			d.Name = "Replaced"
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, d.Key).Name).ToNot(Equal("Replaced"))
		})

		It("Should refuse a device on a rack that does not exist", func(
			ctx SpecContext,
		) {
			missing := rack.NewKey(1, 999)
			d := newDevice()
			d.Rack = missing
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(MatchError(fmt.Sprintf(
				"rack: rack %d does not exist: validation error",
				missing,
			)))
		})
	})

	Describe("Update", func() {
		It("Should change one field and keep the others", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Identifier = new("dev1")
					return d, nil
				},
			)).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Identifier).To(Equal(new("dev1")))
			Expect(got.Serial).To(Equal(d.Serial))
		})

		It("Should keep the key when change clears it", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Key = uuid.Nil()
					return d, nil
				},
			)).To(Succeed())
			Expect(retrieve(ctx, d.Key).Key).To(Equal(d.Key))
		})

		It("Should rename the status with the device", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Name = "Renamed"
					return d, nil
				},
			)).To(Succeed())
			Expect(retrieveStatus(ctx, d.Key).Name).To(Equal("Renamed"))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			d := create(ctx)
			s := retrieveStatus(ctx, d.Key)
			s.Variant = status.VariantSuccess
			s.Message = "Connected"
			Expect(stat.NewWriter(tx).Set(ctx, &s)).To(Succeed())
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Rack = other.Key
					return d, nil
				},
			)).To(Succeed())
			got := retrieveStatus(ctx, d.Key)
			Expect(got.Details.Rack).To(Equal(other.Key))
			Expect(got.Variant).To(Equal(status.VariantSuccess))
			Expect(got.Message).To(Equal("Connected"))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(stat.NewWriter(tx).DeleteOwned(
				ctx,
				device.ResourceID(d.Key),
			)).To(Succeed())
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Name = "Renamed"
					return d, nil
				},
			)).To(Succeed())
			s := retrieveStatus(ctx, d.Key)
			Expect(s.Name).To(Equal("Renamed"))
			Expect(s.Variant).To(Equal(status.VariantInfo))
			Expect(s.Message).To(Equal("Waiting for the Driver"))
			Expect(
				s.Details,
			).To(Equal(device.StatusDetails{Rack: rackKey, Device: d.Key}))
		})

		It("Should return the error change returns", func(ctx SpecContext) {
			d := create(ctx)
			err := errors.New("change failed")
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(device.Device) (device.Device, error) {
					return device.Device{}, err
				},
			)).To(MatchError(err))
		})

		It("Should reject an invalid result", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Name = ""
					return d, nil
				},
			)).To(MatchError(ContainSubstring("name: required")))
		})

		It("Should refuse a move to a rack that does not exist", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			missing := rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Rack = missing
					return d, nil
				},
			)).To(MatchError(fmt.Sprintf(
				"rack: rack %d does not exist: validation error",
				missing,
			)))
		})

		It("Should return not found for a missing device", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Update(
				ctx,
				uuid.New(),
				func(d device.Device) (device.Device, error) { return d, nil },
			)).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Apply", func() {
		It("Should write identity fields and keep configuration", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.Identifier = new("dev1")
					return d, nil
				},
			)).To(Succeed())
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: device.Identity{
					Rack:         rackKey,
					Serial:       new("02B"),
					ResourceName: "Mod2",
					Alias:        "cDAQ1Mod2",
					Model:        "PXI-6259",
					Hardware:     &device.Hardware{AIMinRate: new(telem.Rate(10))},
				}},
			})).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Serial).To(Equal(new("02B")))
			Expect(got.ResourceName).To(Equal("Mod2"))
			Expect(got.Alias).To(Equal("cDAQ1Mod2"))
			Expect(got.Model).To(Equal("PXI-6259"))
			Expect(got.Hardware).To(HaveField("AIMinRate", Equal(new(telem.Rate(10)))))
			Expect(got.Name).To(Equal(d.Name))
			Expect(got.Identifier).To(Equal(new("dev1")))
		})

		It("Should write configuration fields and keep identity", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.ConfigurationUpdate{
					Configuration: device.Configuration{
						Name:       "Renamed",
						Identifier: new("dev1"),
					},
				},
			})).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Identifier).To(Equal(new("dev1")))
			Expect(got.Serial).To(Equal(d.Serial))
			Expect(retrieveStatus(ctx, d.Key).Name).To(Equal("Renamed"))
		})

		It("Should clear the identifier that a configuration update leaves out", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.ConfigurationUpdate{
					Configuration: device.Configuration{
						Name:       "Renamed",
						Identifier: new("dev1"),
					},
				},
			})).To(Succeed())
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.ConfigurationUpdate{
					Configuration: device.Configuration{Name: "Renamed"},
				},
			})).To(Succeed())
			Expect(retrieve(ctx, d.Key).Identifier).To(BeNil())
		})

		It("Should clear the ports that a configuration update leaves out", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			keys := createChannels(ctx, 2)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.AnalogInput = device.AnalogInputPorts{
						Index:    new(keys[0]),
						Channels: map[uint16]channel.Key{0: keys[1]},
					}
					return d, nil
				},
			)).To(Succeed())
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.ConfigurationUpdate{
					Configuration: device.Configuration{
						Name:       "Renamed",
						Identifier: new("dev1"),
					},
				},
			})).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.AnalogInput.Index).To(BeZero())
			Expect(got.AnalogInput.Channels).To(BeEmpty())
		})

		It("Should return not found for a missing device", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, uuid.New(), device.Update{
				Variant: device.ConfigurationUpdate{
					Configuration: device.Configuration{Name: "Renamed"},
				},
			})).To(MatchError(query.ErrNotFound))
		})

		DescribeTable(
			"Should reject an invalid update",
			func(ctx SpecContext, update device.Update, message string) {
				d := create(ctx)
				Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, update)).
					To(MatchError(ContainSubstring(message)))
			},
			Entry("no group", device.Update{}, "no field group"),
			Entry(
				"identity",
				device.Update{Variant: device.IdentityUpdate{}},
				"required",
			),
			Entry(
				"configuration",
				device.Update{Variant: device.ConfigurationUpdate{}},
				"required",
			),
		)

		const identifierMessage = "Identifier must be 2 to 12 characters"

		DescribeTable("Should reject an invalid identifier",
			func(ctx SpecContext, identifier string) {
				d := create(ctx)
				Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
					Variant: device.ConfigurationUpdate{
						Configuration: device.Configuration{
							Name:       "Renamed",
							Identifier: &identifier,
						},
					},
				})).To(MatchError(ContainSubstring(identifierMessage)))
				Expect(svc.NewWriter(tx).Update(
					ctx,
					d.Key,
					func(d device.Device) (device.Device, error) {
						d.Identifier = &identifier
						return d, nil
					},
				)).To(MatchError(ContainSubstring(identifierMessage)))
			},
			Entry("an empty identifier", ""),
			Entry("one character", "a"),
			Entry("thirteen characters", "abcdefghijklm"),
			Entry("a leading digit", "1dev"),
			Entry("a leading underscore", "_dev"),
			Entry("a hyphen", "dev-1"),
		)

		It("Should refuse to create a device with an invalid identifier", func(
			ctx SpecContext,
		) {
			d := newDevice()
			d.Identifier = new("1dev")
			Expect(svc.NewWriter(tx).Create(ctx, &d)).
				To(MatchError(ContainSubstring(identifierMessage)))
		})

		DescribeTable("Should accept a valid identifier",
			func(ctx SpecContext, identifier *string) {
				d := create(ctx)
				Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
					Variant: device.ConfigurationUpdate{
						Configuration: device.Configuration{
							Name:       "Renamed",
							Identifier: identifier,
						},
					},
				})).To(Succeed())
				Expect(retrieve(ctx, d.Key).Identifier).To(Equal(identifier))
			},
			Entry("an absent identifier, which leaves the device unconfigured", nil),
			Entry("two characters", new("d1")),
			Entry("twelve characters", new("Dev_12345678")),
		)

		newIdentity := func() device.Identity {
			return device.Identity{
				Rack:         rackKey,
				Serial:       new("02B"),
				ResourceName: "Mod2",
				Model:        "PXI-6259",
			}
		}

		DescribeTable("Should reject an identity without a required field",
			func(ctx SpecContext, field string, unset func(*device.Identity)) {
				d := create(ctx)
				identity := newIdentity()
				unset(&identity)
				Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
					Variant: device.IdentityUpdate{Identity: identity},
				})).To(MatchError(ContainSubstring(field + ": required")))
			},
			Entry("resource name", "resource_name", func(i *device.Identity) {
				i.ResourceName = ""
			}),
			Entry("model", "model", func(i *device.Identity) { i.Model = "" }),
		)

		It("Should reject an empty serial", func(ctx SpecContext) {
			d := create(ctx)
			identity := newIdentity()
			identity.Serial = new("")
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(MatchError(ContainSubstring("serial")))
			empty := newDevice()
			empty.Serial = new("")
			Expect(svc.NewWriter(tx).Create(ctx, &empty)).
				To(MatchError(ContainSubstring("serial")))
		})

		It("Should refuse a serial that another device holds", func(ctx SpecContext) {
			taken := create(ctx)
			d := create(ctx)
			identity := newIdentity()
			identity.Serial = taken.Serial
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(MatchError(query.ErrUniqueViolation))
		})

		It("Should accept an identity without a serial", func(ctx SpecContext) {
			d := create(ctx)
			identity := newIdentity()
			identity.Serial = nil
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Serial).To(BeNil())
			Expect(got.ResourceName).To(Equal("Mod2"))
		})

		It("Should reject a hardware rate that is not greater than 0", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			identity := newIdentity()
			identity.Hardware = &device.Hardware{
				AIMaxSingleChannelRate: new(telem.Rate(0)),
			}
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(MatchError(validate.ErrValidation))
		})

		It("Should keep the stored hardware when an identity update has none", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			identity := newIdentity()
			identity.Hardware = &device.Hardware{AIMinRate: new(telem.Rate(10))}
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(Succeed())
			identity.Hardware = nil
			identity.Model = "PXI-6259A"
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.Model).To(Equal("PXI-6259A"))
			Expect(got.Hardware).To(HaveField("AIMinRate", Equal(new(telem.Rate(10)))))
		})

		It("Should set the chassis of an identity update, then clear it", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			c := createChassis(ctx)
			identity := newIdentity()
			identity.Chassis = &c
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(Succeed())
			Expect(retrieve(ctx, d.Key).Chassis).To(Equal(&c))
			identity.Chassis = nil
			Expect(svc.NewWriter(tx).ApplyUpdate(ctx, d.Key, device.Update{
				Variant: device.IdentityUpdate{Identity: identity},
			})).To(Succeed())
			Expect(retrieve(ctx, d.Key).Chassis).To(BeNil())
		})
	})

	Describe("Channels", func() {
		bind := func(ctx context.Context, key device.Key, ch channel.Key) error {
			return svc.NewWriter(tx).Update(
				ctx,
				key,
				func(d device.Device) (device.Device, error) {
					d.AnalogInput.Channels = map[uint16]channel.Key{0: ch}
					d.DigitalOutput = map[uint16]device.DigitalOutputChannels{
						1: {Lines: map[uint8]device.CommandStatePair{
							2: {Command: &ch},
						}},
					}
					return d, nil
				},
			)
		}

		It("Should reject a binding to a missing channel", func(ctx SpecContext) {
			d := create(ctx)
			Expect(bind(ctx, d.Key, 99999)).
				To(MatchError(ContainSubstring("channel 99999 does not exist")))
		})

		It("Should make the device a use of each channel it binds, by direction", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			chs := createChannels(ctx, 2)
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.AnalogInput.Channels = map[uint16]channel.Key{0: chs[0]}
					d.DigitalOutput = map[uint16]device.DigitalOutputChannels{
						1: {Lines: map[uint8]device.CommandStatePair{
							2: {Command: &chs[1]},
						}},
					}
					return d, nil
				},
			)).To(Succeed())
			holder := gorp.Target{Table: "ni_device", Key: gorp.FormatKey(d.Key)}
			Expect(channelSvc.Uses(ctx, tx, chs)).To(Equal([][]channel.Use{
				{{Holder: holder, Direction: channel.DirectionWrite}},
				{{Holder: holder, Direction: channel.DirectionRead}},
			}))
		})

		It("Should keep a channel that a device binds from being deleted", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			ch := createChannels(ctx, 1)[0]
			Expect(bind(ctx, d.Key, ch)).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, ch, false)).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Migration", func() {
		It("Should turn a stored unknown status into a pending status", func(
			ctx SpecContext,
		) {
			mDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(mDB.Run)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: mDB}))
			mStat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: mDB}))
			stored := status.Status[any]{
				Key: uuid.New().String(),
				Owner: &resource.ID{
					Type: resource.TypeNIDevice,
					Key:  uuid.New().String(),
				},
				Time:    telem.Now(),
				Variant: status.VariantWarning,
				Message: "Status unknown",
			}
			Expect(mDB.WithTx(ctx, func(tx gorp.Tx) error {
				return mStat.NewMigrationWriter(tx).Set(ctx, stored)
			})).To(Succeed())
			MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			var got status.Status[any]
			Expect(mStat.NewRetrieve[any]().
				Where(status.MatchKeys[any](stored.Key)).
				Entry(&got).
				Exec(ctx, mDB)).To(Succeed())
			Expect(got.Variant).To(Equal(status.VariantInfo))
			Expect(got.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should require an identity update before a migrated physical device is "+
			"configured", func(ctx SpecContext) {
			mDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(mDB.Run)
			mStat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: mDB}))
			MustOpen(
				group.OpenService(ctx, group.ServiceConfig{
					DB:        mDB,
					NameRules: channeltestutil.NameRules(),
				}),
			)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: mDB}))
			mRole := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: mDB}))
			mRack := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:         mDB,
				HostKey:    1,
				Status:     mStat,
				DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, mDB, mRole)),
			}))
			MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			old := v0.Device{
				Key:    uuid.New(),
				Rack:   mRack.EmbeddedKey,
				Name:   "PXI-6255",
				Serial: "01A",
				Model:  "PXI-6255",
			}
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, v0.Device]{DB: mDB}))
			Expect(gorp.NewCreate[v0.Key, v0.Device]().Entry(&old).Exec(ctx, mDB)).
				To(Succeed())
			mSvc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			apply := func(update device.Update) error {
				return mDB.WithTx(ctx, func(tx gorp.Tx) error {
					return mSvc.NewWriter(tx).ApplyUpdate(ctx, old.Key, update)
				})
			}
			configure := device.Update{Variant: device.ConfigurationUpdate{
				Configuration: device.Configuration{Name: "Renamed"},
			}}
			Expect(apply(configure)).
				To(MatchError(ContainSubstring("resource_name: required")))
			Expect(apply(device.Update{Variant: device.IdentityUpdate{
				Identity: device.Identity{
					Rack:         old.Rack,
					Serial:       new(old.Serial),
					ResourceName: "Mod1",
					Model:        old.Model,
				},
			}})).To(Succeed())
			Expect(apply(configure)).To(Succeed())
		})

		It("Should keep the configured, then most recently reported, device of a "+
			"duplicate serial", func(
			ctx SpecContext,
		) {
			mDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(mDB.Run)
			mStat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: mDB}))
			MustOpen(group.OpenService(ctx, group.ServiceConfig{
				DB:        mDB,
				NameRules: channeltestutil.NameRules(),
			}))
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: mDB}))
			mRole := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: mDB}))
			mRack := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:         mDB,
				HostKey:    1,
				Status:     mStat,
				DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, mDB, mRole)),
			}))
			MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			// Statuses name their owner through the table, so a stand-in v0 table takes
			// its name until the service opens.
			oldTable := MustSucceed(gorp.OpenTable(
				ctx,
				gorp.TableConfig[v0.Key, v0.Device]{DB: mDB, Name: "ni_device"},
			))
			newOld := func(serial string) v0.Device {
				return v0.Device{
					Key:    uuid.New(),
					Rack:   mRack.EmbeddedKey,
					Name:   "PXI-6255",
					Serial: serial,
					Model:  "PXI-6255",
				}
			}
			stale, fresh, silent := newOld("01A"), newOld("01A"), newOld("01A")
			other, simulatedA, simulatedB := newOld("02B"), newOld(""), newOld("")
			configured, unconfigured := newOld("03C"), newOld("03C")
			configured.Identifier = "dev1"
			olds := []v0.Device{
				stale,
				fresh,
				silent,
				other,
				simulatedA,
				simulatedB,
				configured,
				unconfigured,
			}
			Expect(gorp.NewCreate[v0.Key, v0.Device]().Entries(&olds).Exec(ctx, mDB)).
				To(Succeed())
			for d, t := range map[v0.Key]telem.TimeStamp{
				stale.Key:        1,
				fresh.Key:        2,
				configured.Key:   1,
				unconfigured.Key: 2,
			} {
				Expect(mDB.WithTx(ctx, func(tx gorp.Tx) error {
					return mStat.NewWriter(tx).Set(ctx, &device.Status{
						Key:     uuid.New().String(),
						Owner:   new(device.ResourceID(d)),
						Time:    t,
						Variant: status.VariantSuccess,
						Details: device.StatusDetails{Device: d},
					})
				})).To(Succeed())
			}
			Expect(oldTable.Close()).To(Succeed())
			mSvc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			var kept []device.Device
			Expect(mSvc.NewRetrieve().Entries(&kept).Exec(ctx, mDB)).To(Succeed())
			Expect(lo.Map(kept, func(d device.Device, _ int) device.Key {
				return d.Key
			})).To(ConsistOf(
				fresh.Key,
				other.Key,
				simulatedA.Key,
				simulatedB.Key,
				configured.Key,
			))
			for _, d := range []v0.Device{stale, silent, unconfigured} {
				staged, closer := MustSucceed2(mDB.Get(
					[]byte("sy_ni_device_quarantine/" + d.Key.String()),
				))
				Expect(string(staged)).To(ContainSubstring(d.Key.String()))
				Expect(closer.Close()).To(Succeed())
			}
			var left []device.Status
			Expect(mStat.NewRetrieve[device.StatusDetails]().
				Where(status.MatchOwners[device.StatusDetails](
					device.ResourceID(stale.Key),
				)).
				Entries(&left).
				Exec(ctx, mDB)).To(Succeed())
			Expect(left).To(BeEmpty())
			Expect(mDB.WithTx(ctx, func(tx gorp.Tx) error {
				d := newOld("01A")
				return mSvc.NewWriter(tx).Create(ctx, &device.Device{
					Key:          d.Key,
					Rack:         d.Rack,
					Name:         d.Name,
					Serial:       new("01A"),
					ResourceName: "Mod9",
					Model:        d.Model,
				})
			})).To(MatchError(query.ErrUniqueViolation))
		})

		It("Should drop the bindings to channels deleted before the upgrade", func(
			ctx SpecContext,
		) {
			mNode := testutil.NewNode(ctx)
			mDB := mNode.DB
			mStat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: mDB}))
			MustOpen(
				group.OpenService(ctx, group.ServiceConfig{
					DB:        mDB,
					NameRules: channeltestutil.NameRules(),
				}),
			)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: mDB}))
			mRole := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: mDB}))
			mRack := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:         mDB,
				HostKey:    mNode.Identity.HostKey,
				Status:     mStat,
				DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, mDB, mRole)),
			}))
			MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			mChannel := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: mNode.Channel,
				TS:      mNode.Storage.TS,
				Framer:  mNode.Framer,
				DB:      mDB,
				HostKey: mNode.Identity.HostKey,
				Status:  mStat,
			}))
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, mDB, mChannel, 2))
			kept, deleted := keys[0], keys[1]
			Expect(mDB.WithTx(ctx, func(tx gorp.Tx) error {
				return mChannel.NewWriter(tx).Delete(ctx, deleted, false)
			})).To(Succeed())
			old := v0.Device{
				Key:       uuid.New(),
				Rack:      mRack.EmbeddedKey,
				Name:      "PXI-6255",
				Serial:    "Mod1",
				Model:     "PXI-6255",
				Simulated: true,
				AnalogInput: v0.InputPorts{
					Index:    deleted,
					Channels: map[string]channel.Key{"0": kept, "1": deleted},
				},
			}
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, v0.Device]{DB: mDB}))
			Expect(gorp.NewCreate[v0.Key, v0.Device]().Entry(&old).Exec(ctx, mDB)).
				To(Succeed())
			mSvc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:     mDB,
				Status: mStat,
			}))
			var got device.Device
			Expect(mSvc.NewRetrieve().
				Where(device.MatchKeys(old.Key)).
				Entry(&got).
				Exec(ctx, mDB)).To(Succeed())
			Expect(got.AnalogInput.Index).To(BeZero())
			Expect(got.AnalogInput.Channels).
				To(Equal(map[uint16]channel.Key{0: kept}))
			Expect(got.Validate()).To(Succeed())
		})
	})

	Describe("DropDangling", func() {
		It("Should drop channels that do not exist and keep the rest", func(
			ctx SpecContext,
		) {
			kept := createChannels(ctx, 1)[0]
			d := newDevice()
			d.AnalogInput.Channels = map[uint16]channel.Key{0: kept, 1: 999999}
			Expect(svc.DropDangling(ctx, tx, &d)).To(BeTrue())
			Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{0: kept}))
		})

		It("Should report false when every channel exists", func(ctx SpecContext) {
			kept := createChannels(ctx, 1)[0]
			d := newDevice()
			d.AnalogInput.Channels = map[uint16]channel.Key{0: kept}
			Expect(svc.DropDangling(ctx, tx, &d)).To(BeFalse())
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
				Where(device.MatchSerials(*d.Serial)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(d.Key))
		})
	})

	Describe("Chassis", func() {
		It("Should match devices by chassis", func(ctx SpecContext) {
			key := createChassis(ctx)
			d := newDevice()
			d.Chassis = &key
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			create(ctx)
			var got []device.Device
			Expect(svc.NewRetrieve().
				Where(device.MatchChassisList(key)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(d.Key))
		})

		It("Should delete a device and its status with its chassis", func(
			ctx SpecContext,
		) {
			key := createChassis(ctx)
			d := newDevice()
			d.Chassis = &key
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
			Expect(chassisSvc.NewWriter(tx).Delete(ctx, key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(device.MatchKeys(d.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var s device.Status
			Expect(stat.NewRetrieve[device.StatusDetails]().
				Where(status.MatchOwners[device.StatusDetails](d.ResourceID())).
				Entry(&s).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Resources", func() {
		It("Should name each device by its name", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{d.ResourceID()})).
				To(Equal([]resource.Resource{{ID: d.ResourceID(), Name: d.Name}}))
		})

		It("Should parse the key of a device resource ID", func() {
			key := uuid.New()
			Expect(device.KeyFromResourceID(device.ResourceID(key))).To(Equal(key))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeNIDevice,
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
})
