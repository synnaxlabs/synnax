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
	"github.com/synnaxlabs/gorp"
	apidevice "github.com/synnaxlabs/synnax/pkg/api/ni/device"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var deviceType = resource.ID{Type: resource.TypeNIDevice}

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	// grantWrites lets u write any NI device, its status, and the rack it sits on.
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
		d := device.Device{
			Rack:         svc.Rack.EmbeddedKey,
			Name:         "PXI-6255 " + uuid.New().String(),
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
		}
		for _, override := range overrides {
			override(&d)
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NI.Devices.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	retrieveDevice := func(ctx SpecContext, key device.Key) device.Device {
		GinkgoHelper()
		var d device.Device
		Expect(svc.NI.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)).To(Succeed())
		return d
	}
	deleteDevice := func(ctx SpecContext, key device.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apidevice.ServiceConfig)) {
				cfg := apidevice.ServiceConfig{
					Device: svc.NI.Devices,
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
				Device: svc.NI.Devices,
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
			record := device.Device{
				Rack:         svc.Rack.EmbeddedKey,
				Name:         name,
				Serial:       new(uuid.New().String()),
				ResourceName: uuid.New().String(),
				Model:        "PXI-6255",
			}
			res, err := create(testutil.AuthedCtx(ctx, u), apidevice.CreateRequest{
				Devices:       []device.Device{record},
				RenameIfTaken: renameIfTaken,
			})
			if err != nil {
				return "", err
			}
			DeferCleanup(deleteDevice, res.Devices[0].Key)
			return res.Devices[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				serial, resourceName := uuid.New().String(), uuid.New().String()
				req := func() apidevice.CreateRequest {
					return apidevice.CreateRequest{Devices: []device.Device{{
						Rack:         svc.Rack.EmbeddedKey,
						Name:         "Module",
						Serial:       new(serial),
						ResourceName: resourceName,
						Model:        "PXI-6255",
					}}}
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
				apidevice.CreateRequest{Devices: []device.Device{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Module",
					Serial:       new(uuid.New().String()),
					ResourceName: uuid.New().String(),
					Model:        "PXI-6255",
				}}},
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
				"sy_ni_device_action_set",
			)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{
					Devices: []device.Device{{
						Rack:         svc.Rack.EmbeddedKey,
						Name:         "Module",
						Serial:       new(uuid.New().String()),
						ResourceName: uuid.New().String(),
						Model:        "PXI-6255",
					}},
					DispatchKey: "dk-create",
				},
			))
			deleteDevice(ctx, res.Devices[0].Key)
			Expect(next(res.Devices[0].Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Module",
					Serial:       new(uuid.New().String()),
					ResourceName: uuid.New().String(),
					Model:        "PXI-6255",
					Status:       &device.Status{Message: "Connected"},
				}}},
			))
			Expect(res.Devices[0].Status).To(BeNil())
			deleteDevice(ctx, res.Devices[0].Key)
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apidevice.CreateRequest{Devices: []device.Device{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Module",
					ResourceName: uuid.New().String(),
					Model:        "PXI-6255",
				}}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should refuse a device whose key exists", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			d.Name = "Replaced"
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
			d := createDevice(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{Key: &filter.Set[device.Key]{Eq: &d.Key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by serial and attach the status", func(ctx SpecContext) {
			d := createDevice(ctx)
			createDevice(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where:         &device.Where{Serial: &filter.String{Eq: d.Serial}},
					IncludeStatus: true,
				},
			))
			Expect(res.Devices).To(HaveLen(1))
			Expect(res.Devices[0].Key).To(Equal(d.Key))
			Expect(res.Devices[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		DescribeTable(
			"Should filter by each request field",
			func(ctx SpecContext, filter func(*apidevice.RetrieveRequest, device.Device)) {
				d := createDevice(ctx)
				other := rack.Rack{Name: "Other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				createDevice(ctx, func(o *device.Device) {
					o.Rack = other.Key
					o.Name = "Other"
					o.Model = "Other"
				})
				grantRetrieve(ctx)
				var req apidevice.RetrieveRequest
				filter(&req, d)
				res := MustSucceed(retrieve(testutil.AuthedCtx(ctx, u), req))
				Expect(res.Devices).To(HaveLen(1))
				Expect(res.Devices[0].Key).To(Equal(d.Key))
			},
			Entry("names", func(r *apidevice.RetrieveRequest, d device.Device) {
				r.Where = &device.Where{Name: &filter.String{Eq: &d.Name}}
			}),
			Entry("models", func(r *apidevice.RetrieveRequest, d device.Device) {
				r.Where = &device.Where{Model: &filter.String{Eq: &d.Model}}
			}),
			Entry("racks", func(r *apidevice.RetrieveRequest, d device.Device) {
				r.Where = &device.Where{Rack: &filter.Set[rack.Key]{Eq: &d.Rack}}
			}),
			Entry("search term", func(r *apidevice.RetrieveRequest, d device.Device) {
				r.SearchTerm = d.Name
			}),
		)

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

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apidevice.RetrieveRequest{
				Where: &device.Where{Model: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.model.regex: error parsing regexp")),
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
	})

	Describe("Dispatch", func() {
		rename := func(key device.Key) apidevice.DispatchRequest {
			return apidevice.DispatchRequest{
				Key: key,
				Actions: []device.Action{device.NewSetAction(device.SetPayload{
					Path:  []string{"name"},
					Value: "Renamed",
				})},
			}
		}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantWrites(ctx, d.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), rename(d.Key)))
			got := retrieveDevice(ctx, d.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Serial).To(Equal(d.Serial))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			d := createDevice(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(d.Key))).
				Error().To(MatchError(access.ErrDenied))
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
			Expect(svc.NI.Devices.NewRetrieve().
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
			Expect(svc.NI.Devices.NewRetrieve().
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
					d.Model = "PXIe-6341"
					d.Hardware = &device.Hardware{
						AnalogInputs: []device.AnalogInputPort{{Port: 0}, {Port: 2}},
					}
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
						Name: uuid.New().String(), Type: "ni_analog_read",
						Config: msgpack.EncodedJSON{
							"channels": []any{
								map[string]any{
									"key": "a", "type": "ai_voltage", "port": 0,
									"channel": chs[0].Key(),
									"device":  old.Key.String(),
								},
								map[string]any{
									"key": "b", "type": "ai_voltage", "port": 20,
									"channel": chs[1].Key(),
									"device":  old.Key.String(),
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
									chs[1].Name+" (the device has no port ai20)",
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
					Channels: channel.Keys{chs[1].Key()}, Address: "ai20",
					Task: read.Key, Reason: "the device has no port ai20",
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
				req.Changes = []move.Change{{Channel: chs[1].Key(), To: "ai2"}}
				res := MustSucceed(replace(testutil.AuthedCtx(ctx, u), req))
				Expect(res.Moved).To(HaveExactElements(
					HaveField("To.Address", "ai2"),
				))
				got := retrieveDevice(ctx, old.Key)
				Expect(got.Name).To(Equal(old.Name))
				Expect(got.Model).To(Equal(next.Model))
				Expect(config(ctx)["channels"]).To(HaveExactElements(
					HaveKeyWithValue(
						"port",
						BeNumerically("==", 0),
					),
					HaveKeyWithValue("port", BeNumerically("==", 2)),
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
