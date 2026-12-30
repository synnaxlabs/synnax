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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apidevice "github.com/synnaxlabs/synnax/pkg/api/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var deviceType = resource.ID{Type: resource.TypeLabjackDevice}

var _ = Describe("Service", func() {
	var (
		u      user.User
		serial uint32
	)
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	edit := func(d device.Device, change func(*device.Device)) device.Device {
		change(&d)
		return d
	}
	newDevice := func(overrides ...func(*device.Device)) device.Device {
		serial++
		b := device.Device{
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "T7 " + uuid.New().String(),
			Serial:     serial,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
		for _, override := range overrides {
			override(&b)
		}
		return b
	}
	// grantWrites lets u write any LabJack device, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.GrantWrites(ctx, db, svc, u, deviceType, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, deviceType)
	}
	createDevice := func(ctx SpecContext, overrides ...func(*device.Device)) device.Device {
		GinkgoHelper()
		d := newDevice(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.LabJack.Devices.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	retrieveDevice := func(ctx SpecContext, key device.Key) device.Device {
		GinkgoHelper()
		var d device.Device
		Expect(svc.LabJack.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)).To(Succeed())
		return d
	}
	deleteDevice := func(ctx SpecContext, key device.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.LabJack.Devices.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apidevice.ServiceConfig)) {
				cfg := apidevice.ServiceConfig{
					Device: svc.LabJack.Devices,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apidevice.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("device", "device", func(c *apidevice.ServiceConfig) {
				c.Device = nil
			}),
			Entry("status", "status", func(c *apidevice.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apidevice.ServiceConfig{
				Device: svc.LabJack.Devices,
				Move:   svc.TaskMove,
			}
			Expect(apidevice.NewService(base, apidevice.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		testutil.ItRenamesIfTaken(func(
			ctx context.Context, name string, renameIfTaken bool,
		) (string, error) {
			testutil.GrantWrites(
				ctx, db, svc, u, deviceType, svc.Rack.EmbeddedKey.ResourceID(),
			)
			record := newDevice()
			record.Key, record.Name = uuid.Nil(), name
			res, err := create(testutil.AuthedCtx(ctx, u), apidevice.CreateRequest{
				Devices:       []device.Device{record},
				RenameIfTaken: renameIfTaken,
			})
			if err != nil {
				return "", err
			}
			return res.Devices[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				d := newDevice()
				req := func() apidevice.CreateRequest {
					return apidevice.CreateRequest{Devices: []device.Device{d}}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Devices[0].Key).To(Equal(res.Devices[0].Key))
				Expect(res.Devices[0].Key).ToNot(Equal(uuid.Nil()))
				deleteDevice(ctx, res.Devices[0].Key)
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{newDevice()}},
			))
			Expect(res.Devices[0].Key).ToNot(Equal(uuid.Nil()))
			deleteDevice(ctx, res.Devices[0].Key)
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_labjack_device_action_set",
			)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{
					Devices:     []device.Device{newDevice()},
					DispatchKey: "dk-create",
				},
			))
			deleteDevice(ctx, res.Devices[0].Key)
			Expect(next(res.Devices[0].Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			d := newDevice(func(b *device.Device) {
				b.Status = &device.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{d}},
			))
			Expect(res.Devices[0].Status).To(BeNil())
			deleteDevice(ctx, res.Devices[0].Key)
		})

		It("Should reject a device with no model", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{{}}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{newDevice()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should refuse a device whose key exists", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			d = edit(d, func(b *device.Device) { b.Name = "Replaced" })
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{d}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieveDevice(ctx, d.Key).Name).ToNot(Equal("Replaced"))
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named device when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createDevice(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{Key: &filter.Set[device.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by serial and attach the status", func(ctx SpecContext) {
			d := createDevice(ctx)
			createDevice(ctx)
			grantRetrieve(ctx)
			serial := d.Serial
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{
						Serial: &filter.Ordered[uint32]{Eq: &serial},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Devices).To(HaveLen(1))
			Expect(res.Devices[0].Key).To(Equal(d.Key))
			Expect(res.Devices[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should filter by model", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantRetrieve(ctx)
			model := device.ModelT7
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{Where: &device.Where{
					Key:   &filter.Set[device.Key]{Eq: new(d.Key)},
					Model: &filter.Set[device.Model]{Eq: &model},
				}},
			))
			Expect(res.Devices).To(HaveLen(1))
			Expect(res.Devices[0].Model).To(Equal(device.ModelT7))
		})

		It("Should find a device by its name", func(ctx SpecContext) {
			d := createDevice(ctx, func(b *device.Device) { b.Name = "Pump LabJack" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{SearchTerm: "pump labjack"},
			))
			Expect(lo.Map(res.Devices, func(d device.Device, _ int) device.Key {
				return d.Key
			})).To(ContainElement(d.Key))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apidevice.RetrieveRequest{
				Where: &device.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no devices for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{Key: &filter.Set[device.Key]{Eq: &missing}},
				},
			))
			Expect(res.Devices).To(BeEmpty())
		})

		testutil.DescribeRetrieve(func() testutil.NameOrder[device.Key] {
			return testutil.NameOrder[device.Key]{
				Create: func(ctx SpecContext, name string) device.Key {
					return createDevice(
						ctx,
						func(d *device.Device) { d.Name = name },
					).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[device.Key],
				) ([]testutil.Named[device.Key], error) {
					req := apidevice.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &device.Where{Name: &filter.String{In: q.Names}}
					}
					if q.Field != "" {
						req.Order = &apidevice.Order{
							Field:      apidevice.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apidevice.Cursor{Key: *q.After, Name: q.AfterName}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make([]testutil.Named[device.Key], len(res.Devices))
					for i, e := range res.Devices {
						named[i] = testutil.Named[device.Key]{Key: e.Key, Name: e.Name}
					}
					return named, nil
				},
			}
		})
	})

	Describe("Dispatch", func() {
		set := func(path string, value any) device.Action {
			return device.NewSetAction(device.SetPayload{
				Path:  []string{path},
				Value: value,
			})
		}
		dispatch := func(
			key device.Key,
			acts ...device.Action,
		) apidevice.DispatchRequest {
			return apidevice.DispatchRequest{Key: key, Actions: acts}
		}

		It("Should apply the actions and keep the other fields", func(
			ctx SpecContext,
		) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				dispatch(d.Key, set("name", "Renamed"), set("identifier", "lj")),
			)).Error().ToNot(HaveOccurred())
			got := retrieveDevice(ctx, d.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Identifier).To(Equal("lj"))
			Expect(got.Serial).To(Equal(d.Serial))
		})

		It("Should refuse another model", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				dispatch(d.Key, set("model", device.ModelT4)),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("model: cannot change from t7 to t4")),
			))
			Expect(retrieveDevice(ctx, d.Key).Model).To(Equal(device.ModelT7))
		})

		It("Should return not found for a missing device", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				dispatch(uuid.New(), set("name", "Missing")),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			d := createDevice(ctx)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				dispatch(d.Key, set("name", "Renamed")),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveDevice(ctx, d.Key).Name).To(Equal(d.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the device when delete is granted", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apidevice.DeleteRequest{Keys: []device.Key{d.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.LabJack.Devices.NewRetrieve().
				Where(device.MatchKeys(d.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			d := createDevice(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apidevice.DeleteRequest{Keys: []device.Key{d.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveDevice(ctx, d.Key).Key).To(Equal(d.Key))
		})
	})

	Describe("Replace", func() {
		It("Should move the hardware of the replacement into the device", func(
			ctx SpecContext,
		) {
			old, next := createDevice(ctx), createDevice(ctx)
			grantWrites(ctx, old.Rack)
			grantRetrieve(ctx)
			Expect(replace(
				testutil.AuthedCtx(ctx, u),
				apidevice.ReplaceRequest{Key: old.Key, Replacement: next.Key},
			)).Error().ToNot(HaveOccurred())
			got := retrieveDevice(ctx, old.Key)
			Expect(got.Name).To(Equal(old.Name))
			Expect(got.Serial).To(Equal(next.Serial))
			Expect(svc.LabJack.Devices.NewRetrieve().
				Where(device.MatchKeys(next.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when the subject can only retrieve", func(
			ctx SpecContext,
		) {
			old, next := createDevice(ctx), createDevice(ctx)
			grantRetrieve(ctx)
			Expect(replace(
				testutil.AuthedCtx(ctx, u),
				apidevice.ReplaceRequest{Key: old.Key, Replacement: next.Key},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveDevice(ctx, old.Key).Serial).To(Equal(old.Serial))
		})

		It("Should reject the request before it names a device that the subject "+
			"cannot retrieve", func(ctx SpecContext) {
			old, next := createDevice(ctx), createDevice(ctx)
			grantWrites(ctx, old.Rack)
			Expect(replace(
				testutil.AuthedCtx(ctx, u),
				apidevice.ReplaceRequest{Key: old.Key, Replacement: next.Key},
			)).Error().To(MatchError(access.ErrDenied))
		})

		Describe("With a device of another model", func() {
			var (
				old, next device.Device
				chs       []channel.Channel
				read      task.Task
			)
			BeforeEach(func(ctx SpecContext) {
				old = createDevice(ctx)
				next = createDevice(ctx, func(d *device.Device) {
					d.Model = device.ModelT4
				})
				chs = make([]channel.Channel, 2)
				for i := range chs {
					chs[i] = channel.Channel{
						Name:     "c" + uuid.New().String()[:8],
						DataType: telem.Float32T,
						Virtual:  true,
					}
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.Channel.NewWriter(tx).
						CreateMany(ctx, &chs); err != nil {
						return err
					}
					read = task.Task{
						Name: uuid.New().String(), Type: "labjack_read",
						Config: msgpack.EncodedJSON{
							"device": old.Key.String(),
							"channels": []any{
								map[string]any{
									"key": "a", "type": "analog", "port": "AIN0",
									"channel": chs[0].Key(),
								},
								map[string]any{
									"key": "b", "type": "analog", "port": "AIN12",
									"channel": chs[1].Key(),
								},
							},
						},
					}
					return svc.Task.NewWriter(tx).Create(ctx, &read)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Task.NewWriter(tx).Delete(ctx, read.Key, false)
					})).To(Succeed())
				})
			})
			grantAll := func(ctx SpecContext) {
				GinkgoHelper()
				grantWrites(ctx, old.Rack)
				testutil.GrantRetrieve(ctx, db, svc, u,
					deviceType,
					resource.ID{Type: resource.TypeTask},
					resource.ID{Type: resource.TypeChannel},
					resource.ID{Type: resource.TypeRack},
				)
				testutil.Grant(ctx, db, svc, u,
					[]access.Action{access.ActionUpdate},
					resource.ID{Type: resource.TypeTask},
				)
			}
			request := func() apidevice.ReplaceRequest {
				return apidevice.ReplaceRequest{Key: old.Key, Replacement: next.Key}
			}
			config := func(ctx SpecContext) msgpack.EncodedJSON {
				GinkgoHelper()
				var t task.Task
				Expect(svc.Task.NewRetrieve().
					Where(task.MatchKeys(read.Key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.Config
			}

			It(
				"Should refuse it while a channel does not fit, and change nothing",
				func(
					ctx SpecContext,
				) {
					grantAll(ctx)
					before := config(ctx)
					Expect(replace(testutil.AuthedCtx(ctx, u), request())).Error().
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(
								ContainSubstring(
									chs[1].Name+" (a T4 has no port AIN12)",
								),
							),
						))
					Expect(config(ctx)).To(Equal(before))
					Expect(retrieveDevice(ctx, old.Key).Model).To(Equal(old.Model))
				},
			)

			It("Should return what does not fit for a dry run, and store nothing", func(
				ctx SpecContext,
			) {
				grantAll(ctx)
				before := config(ctx)
				req := request()
				req.DryRun = true
				res := MustSucceed(replace(testutil.AuthedCtx(ctx, u), req))
				Expect(res.Unfit).To(Equal([]move.Unfit{{
					Channels: channel.Keys{chs[1].Key()}, Address: "AIN12",
					Task: read.Key, Reason: "a T4 has no port AIN12",
				}}))
				Expect(config(ctx)).To(Equal(before))
				Expect(retrieveDevice(ctx, old.Key).Model).To(Equal(old.Model))
				Expect(retrieveDevice(ctx, next.Key).Key).To(Equal(next.Key))
			})

			It("Should move a channel to the port that the request gives it", func(
				ctx SpecContext,
			) {
				grantAll(ctx)
				req := request()
				req.Changes = []move.Change{{Channel: chs[1].Key(), To: "AIN2"}}
				res := MustSucceed(replace(testutil.AuthedCtx(ctx, u), req))
				Expect(res.Moved).To(HaveExactElements(
					HaveField("To.Address", "AIN2"),
				))
				got := retrieveDevice(ctx, old.Key)
				Expect(got.Name).To(Equal(old.Name))
				Expect(got.Model).To(Equal(next.Model))
				Expect(config(ctx)["channels"]).To(HaveExactElements(
					HaveKeyWithValue("port", "AIN0"), HaveKeyWithValue("port", "AIN2"),
				))
			})

			It("Should switch off a channel that the request gives no port", func(
				ctx SpecContext,
			) {
				grantAll(ctx)
				req := request()
				req.Disable = channel.Keys{chs[1].Key()}
				MustSucceed(replace(testutil.AuthedCtx(ctx, u), req))
				Expect(config(ctx)["channels"]).To(HaveExactElements(
					HaveKeyWithValue("disabled", false),
					HaveKeyWithValue("disabled", true),
				))
			})

			It("Should deny a user who cannot update the task", func(ctx SpecContext) {
				grantWrites(ctx, old.Rack)
				testutil.GrantRetrieve(ctx, db, svc, u,
					deviceType,
					resource.ID{Type: resource.TypeTask},
					resource.ID{Type: resource.TypeChannel},
				)
				req := request()
				req.Disable = channel.Keys{chs[1].Key()}
				Expect(replace(testutil.AuthedCtx(ctx, u), req)).Error().
					To(MatchError(access.ErrDenied))
			})
		})
	})
})
