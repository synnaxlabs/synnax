// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis_test

import (
	"bytes"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichassis "github.com/synnaxlabs/synnax/pkg/api/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	chassisType = resource.ID{Type: resource.TypeNIChassis}
	deviceType  = resource.ID{Type: resource.TypeNIDevice}
	statusType  = resource.ID{Type: resource.TypeStatus}
	allWrites   = []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = createUser(ctx) })

	// grantWrites lets u write any NI chassis, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, chassisType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, chassisType)
	}
	createChassis := func(
		ctx SpecContext,
		overrides ...func(*chassis.Chassis),
	) chassis.Chassis {
		GinkgoHelper()
		d := chassis.Chassis{
			Rack:         svc.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			Serial:       uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
		}
		for _, override := range overrides {
			override(&d)
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NI.Chassis.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		return d
	}
	createModule := func(ctx SpecContext, c chassis.Chassis) device.Device {
		GinkgoHelper()
		d := device.Device{
			Rack:         c.Rack,
			Name:         "PXI-6255",
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
			Chassis:      &c.Key,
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
	retrieveChassis := func(ctx SpecContext, key chassis.Key) chassis.Chassis {
		GinkgoHelper()
		var d chassis.Chassis
		Expect(svc.NI.Chassis.NewRetrieve().
			Where(chassis.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)).To(Succeed())
		return d
	}
	deleteChassis := func(ctx SpecContext, key chassis.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Chassis.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apichassis.ServiceConfig)) {
				cfg := apichassis.ServiceConfig{
					Chassis: svc.NI.Chassis,
					Status:  svc.Status,
				}
				unset(&cfg)
				Expect(apichassis.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("chassis", "chassis", func(c *apichassis.ServiceConfig) {
				c.Chassis = nil
			}),
			Entry("status", "status", func(c *apichassis.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apichassis.ServiceConfig{Chassis: svc.NI.Chassis}
			Expect(apichassis.NewService(base, apichassis.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{Chassis: []chassis.Chassis{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Chassis",
					ResourceName: uuid.New().String(),
					Model:        "PXIe-1071",
				}}},
			))
			Expect(res.Chassis[0].Key).ToNot(Equal(uuid.Nil()))
			deleteChassis(ctx, res.Chassis[0].Key)
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_ni_chassis_action_set",
			)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{
					Chassis: []chassis.Chassis{{
						Rack:         svc.Rack.EmbeddedKey,
						Name:         "Chassis",
						ResourceName: uuid.New().String(),
						Model:        "PXIe-1071",
					}},
					DispatchKey: "dk-create",
				},
			))
			deleteChassis(ctx, res.Chassis[0].Key)
			Expect(next(res.Chassis[0].Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{Chassis: []chassis.Chassis{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Chassis",
					ResourceName: uuid.New().String(),
					Model:        "PXIe-1071",
					Status:       &chassis.Status{Message: "Connected"},
				}}},
			))
			Expect(res.Chassis[0].Status).To(BeNil())
			deleteChassis(ctx, res.Chassis[0].Key)
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{Chassis: []chassis.Chassis{{
					Rack:         svc.Rack.EmbeddedKey,
					Name:         "Chassis",
					ResourceName: uuid.New().String(),
					Model:        "PXIe-1071",
				}}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid chassis", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{Chassis: []chassis.Chassis{{
					Rack:  svc.Rack.EmbeddedKey,
					Model: "PXIe-1071",
				}}},
			)).Error().To(MatchError(ContainSubstring("name: required")))
		})

		It("Should refuse a chassis whose key exists", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantWrites(ctx, d.Rack)
			d.Name = "Replaced"
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apichassis.CreateRequest{Chassis: []chassis.Chassis{d}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieveChassis(ctx, d.Key).Name).ToNot(Equal("Replaced"))
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named chassis when retrieve is not granted", func(
			ctx SpecContext,
		) {
			d := createChassis(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{Key: &filter.Set[chassis.Key]{Eq: &d.Key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should leave out the chassis the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			d := createChassis(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{Serial: &filter.String{Eq: &d.Serial}},
				},
			))
			Expect(res.Chassis).To(BeEmpty())
		})

		It("Should filter by serial and attach the status", func(ctx SpecContext) {
			d := createChassis(ctx)
			createChassis(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{
						Serial: &filter.String{Eq: &d.Serial},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Chassis).To(HaveLen(1))
			Expect(res.Chassis[0].Key).To(Equal(d.Key))
			Expect(res.Chassis[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		DescribeTable(
			"Should filter by each request field",
			func(ctx SpecContext, filter func(*apichassis.RetrieveRequest, chassis.Chassis)) {
				d := createChassis(ctx)
				other := rack.Rack{Name: "Other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				createChassis(ctx, func(o *chassis.Chassis) {
					o.Rack = other.Key
					o.Name = "Other"
					o.Model = "Other"
				})
				grantRetrieve(ctx)
				var req apichassis.RetrieveRequest
				filter(&req, d)
				res := MustSucceed(retrieve(testutil.AuthedCtx(ctx, u), req))
				Expect(res.Chassis).To(HaveLen(1))
				Expect(res.Chassis[0].Key).To(Equal(d.Key))
			},
			Entry("names", func(r *apichassis.RetrieveRequest, d chassis.Chassis) {
				r.Where = &chassis.Where{Name: &filter.String{Eq: &d.Name}}
			}),
			Entry("models", func(r *apichassis.RetrieveRequest, d chassis.Chassis) {
				r.Where = &chassis.Where{Model: &filter.String{Eq: &d.Model}}
			}),
			Entry("racks", func(r *apichassis.RetrieveRequest, d chassis.Chassis) {
				r.Where = &chassis.Where{Rack: &filter.Set[rack.Key]{Eq: &d.Rack}}
			}),
			Entry(
				"search term",
				func(r *apichassis.RetrieveRequest, d chassis.Chassis) {
					r.SearchTerm = d.Name
				},
			),
		)

		It("Should select a chassis by resource name", func(ctx SpecContext) {
			d := createChassis(ctx)
			createChassis(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{
						ResourceName: &filter.String{Eq: &d.ResourceName},
					},
				},
			))
			Expect(res.Chassis).To(HaveLen(1))
			Expect(res.Chassis[0].Key).To(Equal(d.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			d := createChassis(ctx)
			createChassis(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{Name: &filter.String{Eq: &d.Name}},
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Chassis).To(HaveLen(1))
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []chassis.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				named := func(name string) chassis.Key {
					GinkgoHelper()
					return createChassis(
						ctx,
						func(d *chassis.Chassis) { d.Name = prefix + name },
					).Key
				}
				beta := named("beta")
				upper := named("Alpha")
				gamma := named("Gamma")
				lower := named("alpha")
				tie := []chassis.Key{upper, lower}
				// Gorp orders equal names by the trailing bytes of the key.
				slices.SortFunc(tie, func(a, b chassis.Key) int {
					slices.Reverse(a[:])
					slices.Reverse(b[:])
					return bytes.Compare(a[:], b[:])
				})
				byName = []chassis.Key{tie[0], tie[1], beta, gamma}
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apichassis.Order) []chassis.Key {
				GinkgoHelper()
				var (
					keys  []chassis.Key
					after *apichassis.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apichassis.RetrieveRequest{
							Where: &chassis.Where{Name: &filter.String{
								In: []string{
									prefix + "beta",
									prefix + "Alpha",
									prefix + "Gamma",
									prefix + "alpha",
								},
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Chassis) == 0 {
						return keys
					}
					last := res.Chassis[len(res.Chassis)-1]
					keys = append(keys, last.Key)
					after = &apichassis.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apichassis.Order{Field: apichassis.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apichassis.Order{
					Field:      apichassis.OrderFieldName,
					Descending: true,
				}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apichassis.RetrieveRequest, message string) {
					Expect(
						retrieve(testutil.AuthedCtx(ctx, u), req),
					).Error().
						To(SatisfyAll(
							BeAssignableToTypeOf(validate.PathError{}),
							MatchError(message),
						))
				},
				Entry(
					"that resumes an order without the order's value",
					apichassis.RetrieveRequest{
						Order: &apichassis.Order{Field: apichassis.OrderFieldName},
						After: &apichassis.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apichassis.RetrieveRequest{
						SearchTerm: "PXI",
						Order:      &apichassis.Order{Field: apichassis.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apichassis.RetrieveRequest{
						Order: &apichassis.Order{Field: "color"},
					},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createChassis(ctx)
			b := createChassis(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apichassis.RetrieveRequest{
				Where: &chassis.Where{
					Name: &filter.String{In: []string{a.Name, b.Name}},
				},
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Chassis).To(HaveLen(1))
			req.After = &apichassis.Cursor{Key: first.Chassis[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Chassis).To(HaveLen(1))
			Expect(second.Chassis[0].Key).ToNot(Equal(first.Chassis[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					SearchTerm: d.Name,
					After:      &apichassis.Cursor{Key: d.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apichassis.RetrieveRequest{
				Where: &chassis.Where{Model: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.model.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no chassis for a zero limit", func(ctx SpecContext) {
			createChassis(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Chassis).To(BeEmpty())
		})

		It("Should return no chassis for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apichassis.RetrieveRequest{
					Where: &chassis.Where{Key: &filter.Set[chassis.Key]{Eq: &missing}},
				},
			))
			Expect(res.Chassis).To(BeEmpty())
		})
	})

	Describe("Update", func() {
		rename := func(key chassis.Key) apichassis.UpdateRequest {
			return apichassis.UpdateRequest{
				Key: key,
				Update: chassis.Update{Variant: chassis.ConfigurationUpdate{
					Configuration: chassis.Configuration{
						Name: "Renamed",
					},
				}},
			}
		}

		It("Should write only the configuration group", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantWrites(ctx, d.Rack)
			res := MustSucceed(update(testutil.AuthedCtx(ctx, u), rename(d.Key)))
			got := retrieveChassis(ctx, d.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Serial).To(Equal(d.Serial))
			Expect(res.Chassis).To(Equal(got))
		})

		It("Should write only the identity group", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantWrites(ctx, d.Rack)
			res := MustSucceed(update(
				testutil.AuthedCtx(ctx, u),
				apichassis.UpdateRequest{
					Key: d.Key,
					Update: chassis.Update{Variant: chassis.IdentityUpdate{
						Identity: chassis.Identity{
							Rack:         d.Rack,
							Serial:       "02B",
							ResourceName: d.ResourceName,
							Model:        d.Model,
						},
					}},
				},
			))
			got := retrieveChassis(ctx, d.Key)
			Expect(got.Serial).To(Equal("02B"))
			Expect(got.Name).To(Equal(d.Name))
			Expect(res.Chassis).To(Equal(got))
		})

		It("Should reject a request with no group", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantWrites(ctx, d.Rack)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				apichassis.UpdateRequest{Key: d.Key},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			d := createChassis(ctx)
			Expect(update(testutil.AuthedCtx(ctx, u), rename(d.Key))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveChassis(ctx, d.Key).Name).To(Equal(d.Name))
		})
	})

	Describe("Dispatch", func() {
		rename := func(key chassis.Key) apichassis.DispatchRequest {
			return apichassis.DispatchRequest{
				Key: key,
				Actions: []chassis.Action{chassis.NewSetAction(chassis.SetPayload{
					Path:  []string{"name"},
					Value: "Renamed",
				})},
			}
		}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			c := createChassis(ctx)
			grantWrites(ctx, c.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), rename(c.Key)))
			got := retrieveChassis(ctx, c.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Serial).To(Equal(c.Serial))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			c := createChassis(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(c.Key))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveChassis(ctx, c.Key).Name).To(Equal(c.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the chassis when delete is granted", func(ctx SpecContext) {
			d := createChassis(ctx)
			grantWrites(ctx, d.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apichassis.DeleteRequest{Keys: []chassis.Key{d.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.NI.Chassis.NewRetrieve().
				Where(chassis.MatchKeys(d.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should require delete access on each module", func(ctx SpecContext) {
			c := createChassis(ctx)
			d := createModule(ctx, c)
			grantWrites(ctx, c.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apichassis.DeleteRequest{Keys: []chassis.Key{c.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(svc.NI.Devices.NewRetrieve().
				Where(device.MatchKeys(d.Key)).
				Exists(ctx, db)).To(BeTrue())
		})

		It("Should delete modules with access to them", func(ctx SpecContext) {
			c := createChassis(ctx)
			d := createModule(ctx, c)
			grantWrites(ctx, c.Rack)
			grant(
				ctx,
				u,
				[]access.Action{access.ActionUpdate, access.ActionDelete},
				deviceType,
			)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apichassis.DeleteRequest{Keys: []chassis.Key{c.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.NI.Devices.NewRetrieve().
				Where(device.MatchKeys(d.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			d := createChassis(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apichassis.DeleteRequest{Keys: []chassis.Key{d.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveChassis(ctx, d.Key).Key).To(Equal(d.Key))
		})
	})
})
