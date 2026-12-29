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
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/content"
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
		groups := MustOpen(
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
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		chassisSvc = MustOpen(chassis.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: stat,
		}))
		tx = DeferClose(db.OpenTx())
	})

	newDevice := func() device.Device {
		return device.Device{
			Rack:         rackKey,
			Name:         "PXI-6255 " + uuid.New().String(),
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
			Name:         "PXIe-1071 " + uuid.New().String(),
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
		set := func(path string, value any) device.Action {
			return device.NewSetAction(device.SetPayload{
				Path:  []string{path},
				Value: value,
			})
		}

		const identifierMessage = "Identifier must be 2 to 12 characters"

		DescribeTable("Should reject an invalid identifier",
			func(ctx SpecContext, identifier string) {
				d := create(ctx)
				act := set("identifier", identifier)
				Expect(svc.NewWriter(tx).Apply(ctx, d.Key, act)).
					To(MatchError(ContainSubstring(identifierMessage)))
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
				// A typed nil pointer would set the zero value, so an absent value
				// sets null.
				var value any
				if identifier != nil {
					value = *identifier
				}
				Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("identifier", value))).
					To(Succeed())
				Expect(retrieve(ctx, d.Key).Identifier).To(Equal(identifier))
			},
			Entry("an absent identifier, which leaves the device unconfigured", nil),
			Entry("two characters", new("d1")),
			Entry("twelve characters", new("Dev_12345678")),
		)

		It(
			"Should store the alias NI-MAX gives a terminal block",
			func(ctx SpecContext) {
				d := newDevice()
				d.Alias = "TB-4302/PXI1Slot2/0"
				Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
				Expect(retrieve(ctx, d.Key).Alias).To(Equal("TB-4302/PXI1Slot2/0"))
			},
		)

		DescribeTable("Should store the alias the scanner reports",
			func(ctx SpecContext, alias string) {
				d := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("alias", alias))).
					To(Succeed())
				Expect(retrieve(ctx, d.Key).Alias).To(Equal(alias))
			},
			Entry("a plain alias", "cDAQ1Mod1"),
			Entry("a terminal block", "TB-4302/PXI1Slot2/0"),
		)

		DescribeTable("Should reject an empty required field",
			func(ctx SpecContext, field string) {
				d := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set(field, ""))).
					To(MatchError(ContainSubstring(field + ": required")))
			},
			Entry("resource name", "resource_name"),
			Entry("model", "model"),
		)

		It("Should reject an empty serial", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("serial", ""))).
				To(MatchError(ContainSubstring("serial")))
			empty := newDevice()
			empty.Serial = new("")
			Expect(svc.NewWriter(tx).Create(ctx, &empty)).
				To(MatchError(ContainSubstring("serial")))
		})

		It("Should refuse a serial that another device holds", func(ctx SpecContext) {
			taken := create(ctx)
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("serial", *taken.Serial))).
				To(MatchError(query.ErrUniqueViolation))
		})

		It("Should accept an absent serial", func(ctx SpecContext) {
			d := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("serial", nil))).
				To(Succeed())
			Expect(retrieve(ctx, d.Key).Serial).To(BeNil())
		})

		It("Should reject a hardware rate that is not greater than 0", func(
			ctx SpecContext,
		) {
			d := create(ctx)
			hardware := device.Hardware{AIMaxSingleChannelRate: new(telem.Rate(0))}
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("hardware", hardware))).
				To(MatchError(validate.ErrValidation))
		})

		It("Should set the chassis, then clear it", func(ctx SpecContext) {
			d := create(ctx)
			c := createChassis(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("chassis", c))).
				To(Succeed())
			Expect(retrieve(ctx, d.Key).Chassis).To(Equal(&c))
			Expect(svc.NewWriter(tx).Apply(ctx, d.Key, set("chassis", nil))).
				To(Succeed())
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
						1: {Lines: map[uint8]channel.CommandStatePair{
							2: {Command: ch},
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
						1: {Lines: map[uint8]channel.CommandStatePair{
							2: {Command: chs[1]},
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

		It("Should take a deleted channel out of the port maps", func(ctx SpecContext) {
			d := create(ctx)
			ch := createChannels(ctx, 1)[0]
			Expect(bind(ctx, d.Key, ch)).To(Succeed())
			Expect(channelSvc.NewWriter(tx).Delete(ctx, ch, false)).To(Succeed())
			got := retrieve(ctx, d.Key)
			Expect(got.AnalogInput.Channels).To(BeEmpty())
			Expect(got.DigitalOutput[1].Lines).To(BeEmpty())
		})
	})

	Describe("Repeated channels", func() {
		DescribeTable(
			"Should refuse a channel that two ports write into, naming both",
			func(ctx SpecContext, message string, set func(*device.Device, channel.Key)) {
				d := newDevice()
				set(&d, createChannels(ctx, 1)[0])
				Expect(svc.NewWriter(tx).Create(ctx, &d)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("two analog inputs",
				"analog_input.channels: ai10 holds the channel of ai2",
				func(d *device.Device, ch channel.Key) {
					d.AnalogInput.Channels = map[uint16]channel.Key{2: ch, 10: ch}
				},
			),
			Entry("an analog input and the temperature channel",
				"analog_input.temperature: temperature holds the channel of ai0",
				func(d *device.Device, ch channel.Key) {
					d.AnalogInput.Channels = map[uint16]channel.Key{0: ch}
					d.AnalogInput.Temperature = &ch
				},
			),
			Entry("two counters",
				"counter_input: ctr1 holds the channel of ctr0",
				func(d *device.Device, ch channel.Key) {
					d.CounterInput = map[uint16]device.CounterInputChannels{
						0: {Channel: &ch},
						1: {Channel: &ch},
					}
				},
			),
			Entry("two digital input lines",
				"digital_input: port1/line0 holds the channel of port0/line3",
				func(d *device.Device, ch channel.Key) {
					d.DigitalInput = map[uint16]device.DigitalInputChannels{
						0: {Lines: map[uint8]channel.Key{3: ch}},
						1: {Lines: map[uint8]channel.Key{0: ch}},
					}
				},
			),
			Entry("a read channel that is also a state channel",
				"analog_output: ao1 holds the channel of ai0",
				func(d *device.Device, ch channel.Key) {
					d.AnalogInput.Channels = map[uint16]channel.Key{0: ch}
					d.AnalogOutput = map[uint16]device.AnalogOutputChannels{
						1: {State: &ch},
					}
				},
			),
			Entry("two digital output states",
				"digital_output: port0/line2 holds the channel of ao0",
				func(d *device.Device, ch channel.Key) {
					d.AnalogOutput = map[uint16]device.AnalogOutputChannels{
						0: {State: &ch},
					}
					d.DigitalOutput = map[uint16]device.DigitalOutputChannels{
						0: {Lines: map[uint8]channel.CommandStatePair{
							2: {Command: ch + 1, State: &ch},
						}},
					}
				},
			),
		)

		It("Should refuse an update that repeats a channel", func(ctx SpecContext) {
			d := create(ctx)
			ch := createChannels(ctx, 1)[0]
			Expect(svc.NewWriter(tx).Update(
				ctx,
				d.Key,
				func(d device.Device) (device.Device, error) {
					d.DigitalInput = map[uint16]device.DigitalInputChannels{
						0: {Lines: map[uint8]channel.Key{0: ch, 1: ch}},
					}
					return d, nil
				},
			)).To(MatchError(ContainSubstring(
				"digital_input: port0/line1 holds the channel of port0/line0",
			)))
		})

		It("Should accept a command channel that serves several outputs", func(
			ctx SpecContext,
		) {
			chs := createChannels(ctx, 3)
			d := newDevice()
			d.AnalogOutput = map[uint16]device.AnalogOutputChannels{
				0: {Command: &chs[0], State: &chs[1]},
			}
			d.DigitalOutput = map[uint16]device.DigitalOutputChannels{
				0: {Lines: map[uint8]channel.CommandStatePair{
					0: {Command: chs[0], State: &chs[2]},
					1: {Command: chs[0]},
				}},
			}
			Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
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
				return mStat.NewMigrationWriter(tx).Set(ctx, &stored)
			})).To(Succeed())
			MustOpen(device.OpenService(ctx, hardware.Config{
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

		It("Should require a resource name before a migrated physical device is "+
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
			MustOpen(chassis.OpenService(ctx, hardware.Config{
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
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Device]{DB: mDB}))
			Expect(gorp.NewCreate[v0.Key, *v0.Device]().Entry(&old).Exec(ctx, mDB)).
				To(Succeed())
			mSvc := MustOpen(device.OpenService(ctx, hardware.Config{
				DB:     mDB,
				Status: mStat,
			}))
			set := func(path string, value any) error {
				return mDB.WithTx(ctx, func(tx gorp.Tx) error {
					return mSvc.NewWriter(tx).Apply(
						ctx,
						old.Key,
						device.NewSetAction(device.SetPayload{
							Path:  []string{path},
							Value: value,
						}),
					)
				})
			}
			Expect(set("name", "Renamed")).
				To(MatchError(ContainSubstring("resource_name: required")))
			Expect(set("resource_name", "Mod1")).To(Succeed())
			Expect(set("name", "Renamed")).To(Succeed())
		})

		It("Should keep the configured, then most recently reported, device of a "+
			"duplicate serial", func(
			ctx SpecContext,
		) {
			mDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(mDB.Run)
			mStat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: mDB}))
			channeltestutil.OpenGroups(ctx, mDB)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: mDB}))
			mRole := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: mDB}))
			mRack := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:         mDB,
				HostKey:    1,
				Status:     mStat,
				DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, mDB, mRole)),
			}))
			MustOpen(chassis.OpenService(ctx, hardware.Config{
				DB:     mDB,
				Status: mStat,
			}))
			// Statuses name their owner through the table, so a stand-in v0 table takes
			// its name until the service opens.
			oldTable := MustSucceed(gorp.OpenTable(
				ctx,
				gorp.TableConfig[v0.Key, *v0.Device]{DB: mDB, Name: "ni_device"},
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
			Expect(
				gorp.NewCreate[v0.Key, *v0.Device]().Entries(new(lo.ToSlicePtr(olds))).
					Exec(ctx, mDB),
			).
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
			mSvc := MustOpen(device.OpenService(ctx, hardware.Config{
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
			mGroup := MustOpen(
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
			MustOpen(chassis.OpenService(ctx, hardware.Config{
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
				Group:   mGroup,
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
				DigitalOutput: v0.OutputPorts{
					Channels: map[string]v0.CommandStatePair{
						"2l3": {Command: deleted, State: kept},
						"2l4": {Command: kept, State: kept},
					},
				},
			}
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Device]{DB: mDB}))
			Expect(gorp.NewCreate[v0.Key, *v0.Device]().Entry(&old).Exec(ctx, mDB)).
				To(Succeed())
			mSvc := MustOpen(device.OpenService(ctx, hardware.Config{
				DB:     mDB,
				Status: mStat,
			}))
			var got device.Device
			Expect(mSvc.NewRetrieve().
				Where(device.MatchKeys(old.Key)).
				Entry(&got).
				Exec(ctx, mDB)).To(Succeed())
			Expect(got.AnalogInput.Channels).
				To(Equal(map[uint16]channel.Key{0: kept}))
			Expect(got.DigitalOutput[2].Lines).To(Equal(
				map[uint8]channel.CommandStatePair{4: {Command: kept}},
			))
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

	Describe("Hash", func() {
		hash := func(ctx context.Context, keys ...device.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, keys...)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key device.Key, path string, value any) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, device.NewSetAction(
				device.SetPayload{Path: []string{path}, Value: value},
			))).To(Succeed())
		}

		It("Should read the device table", func() {
			Expect(device.HashedTables()).To(ConsistOf("ni_device"))
		})

		It("Should change with the alias of any of the devices", func(ctx SpecContext) {
			a, b := create(ctx), create(ctx)
			before := hash(ctx, a.Key, b.Key)
			apply(ctx, a.Key, "alias", "Dev7")
			after := hash(ctx, a.Key, b.Key)
			Expect(after).ToNot(Equal(before))
			apply(ctx, b.Key, "alias", "Dev8")
			Expect(hash(ctx, a.Key, b.Key)).ToNot(Equal(after))
		})

		It("Should not change with a rename", func(ctx SpecContext) {
			d := create(ctx)
			before := hash(ctx, d.Key)
			apply(ctx, d.Key, "name", "Renamed")
			Expect(hash(ctx, d.Key)).To(Equal(before))
		})

		It("Should write a repeated key once", func(ctx SpecContext) {
			d := create(ctx)
			Expect(hash(ctx, d.Key, d.Key)).To(Equal(hash(ctx, d.Key)))
		})

		It("Should hash every missing device alike", func(ctx SpecContext) {
			d := create(ctx)
			missing := hash(ctx, uuid.New())
			Expect(missing).To(Equal(hash(ctx, uuid.New())))
			Expect(missing).ToNot(Equal(hash(ctx, d.Key)))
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

	Describe("The handle of a module", func() {
		createIn := func(
			ctx context.Context,
			key rack.Key,
			slot string,
		) (chassis.Chassis, device.Device) {
			GinkgoHelper()
			c := chassis.Chassis{
				Rack:         key,
				Name:         "NI PXIe-1071",
				Alias:        "PXI1",
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
			}
			Expect(chassisSvc.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &c)).
				To(Succeed())
			d := newDevice()
			d.Rack, d.Chassis = key, &c.Key
			d.Name, d.Alias = "NI "+d.Model, "PXI1"+slot
			Expect(svc.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &d)).
				To(Succeed())
			return c, d
		}
		It("Should have the name of the rack when its chassis has it", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Stand 2"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			c, d := createIn(ctx, rackKey, "Slot2")
			Expect(c.Handle).To(BeEquivalentTo("pxi1"))
			Expect(d.Handle).To(BeEquivalentTo("pxi1slot2"))
			// No other record has pxi1slot3, but the chassis of this one was second.
			c, d = createIn(ctx, other.Key, "Slot3")
			Expect(c.Handle).To(BeEquivalentTo("pxi1_stand_2"))
			Expect(d.Handle).To(BeEquivalentTo("pxi1slot3_stand_2"))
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
						return uuid.Nil(), 0, err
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
