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
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apidevice "github.com/synnaxlabs/synnax/pkg/api/ni/device"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	deviceType = resource.ID{Type: resource.TypeNIDevice}
	statusType = resource.ID{Type: resource.TypeStatus}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	// grantWrites lets u write any NI device, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.Grant(ctx, db, svc, u, testutil.Writes(), deviceType, statusType)
		testutil.Grant(
			ctx,
			db,
			svc,
			u,
			[]access.Action{access.ActionUpdate},
			r.ResourceID(),
		)
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.Grant(
			ctx,
			db,
			svc,
			u,
			[]access.Action{access.ActionRetrieve},
			deviceType,
		)
	}
	createDevice := func(ctx SpecContext, overrides ...func(*device.Device)) device.Device {
		GinkgoHelper()
		d := device.Device{
			Rack:         svc.Rack.EmbeddedKey,
			Name:         "PXI-6255",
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
			base := apidevice.ServiceConfig{Device: svc.NI.Devices}
			Expect(apidevice.NewService(base, apidevice.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				idemKey := uuid.New().String()
				keyed := func(ctx SpecContext) freighter.Context {
					return testutil.KeyedCtx(testutil.AuthedCtx(ctx, u), idemKey)
				}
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
				res := MustSucceed(create(keyed(ctx), req()))
				again := MustSucceed(create(keyed(ctx), req()))
				Expect(again.Devices[0].Key).To(Equal(res.Devices[0].Key))
				Expect(create(keyed(ctx), apidevice.CreateRequest{})).Error().
					To(MatchError(idempotency.ErrMismatch))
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

		It("Should leave out the devices the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			d := createDevice(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{Serial: &filter.String{Eq: d.Serial}},
				},
			))
			Expect(res.Devices).To(BeEmpty())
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

		It("Should cap the results at the limit", func(ctx SpecContext) {
			d := createDevice(ctx)
			createDevice(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					Where: &device.Where{Name: &filter.String{Eq: &d.Name}},
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Devices).To(HaveLen(1))
		})

		testutil.DescribeNameOrder(func() testutil.NameOrder[device.Key] {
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

		It("Should page past the after key", func(ctx SpecContext) {
			a := createDevice(ctx)
			b := createDevice(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apidevice.RetrieveRequest{
				Where: &device.Where{
					Name: &filter.String{In: []string{a.Name, b.Name}},
				},
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Devices).To(HaveLen(1))
			req.After = &apidevice.Cursor{Key: first.Devices[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Devices).To(HaveLen(1))
			Expect(second.Devices[0].Key).ToNot(Equal(first.Devices[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			d := createDevice(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{
					SearchTerm: d.Name,
					After:      &apidevice.Cursor{Key: d.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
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

		It("Should return no devices for a zero limit", func(ctx SpecContext) {
			createDevice(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apidevice.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Devices).To(BeEmpty())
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
})
