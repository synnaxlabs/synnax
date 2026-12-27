// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apicamera "github.com/synnaxlabs/synnax/pkg/api/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	cameraType = resource.ID{Type: resource.TypeRTSPCamera}
	statusType = resource.ID{Type: resource.TypeStatus}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	newCamera := func(overrides ...func(*camera.Camera)) camera.Camera {
		var s camera.Camera
		s.SetDefaults()
		s.Key = uuid.New()
		s.Rack = svc.Rack.EmbeddedKey
		s.Name = "API-" + uuid.New().String()
		s.Address = net.Address{Host: "camera.example.com"}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, cameraType)
	}
	// grantWrites lets u write any RTSP camera, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.GrantWrites(ctx, db, svc, u, cameraType, r.ResourceID())
	}
	retrieveCamera := func(ctx SpecContext, key camera.Key) camera.Camera {
		GinkgoHelper()
		var s camera.Camera
		Expect(svc.RTSP.Cameras.NewRetrieve().
			Where(camera.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	createCamera := func(ctx SpecContext, overrides ...func(*camera.Camera)) camera.Camera {
		GinkgoHelper()
		s := newCamera(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RTSP.Cameras.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apicamera.ServiceConfig)) {
				cfg := apicamera.ServiceConfig{
					Camera: svc.RTSP.Cameras,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apicamera.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("camera", "camera", func(c *apicamera.ServiceConfig) {
				c.Camera = nil
			}),
			Entry("status", "status", func(c *apicamera.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apicamera.ServiceConfig{Camera: svc.RTSP.Cameras}
			Expect(apicamera.NewService(base, apicamera.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named camera when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createCamera(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					Where: &camera.Where{Key: &filter.Set[camera.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by rack and attach the status", func(ctx SpecContext) {
			s := createCamera(ctx)
			createCamera(ctx)
			st := camera.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Camera connected",
				Details: camera.StatusDetails{Camera: s.Key, Connected: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					Where: &camera.Where{
						Name: &filter.String{Eq: &s.Name},
						Rack: &filter.Set[rack.Key]{Eq: &s.Rack},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Cameras).To(HaveLen(1))
			Expect(res.Cameras[0].Key).To(Equal(s.Key))
			Expect(res.Cameras[0].Status.Message).To(Equal("Camera connected"))
			Expect(res.Cameras[0].Status.Details.Connected).To(BeTrue())
		})

		It("Should leave out the cameras the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			name := createCamera(ctx).Name
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					Where: &camera.Where{Name: &filter.String{Eq: &name}},
				},
			))
			Expect(res.Cameras).To(BeEmpty())
		})

		It("Should find a camera by its name", func(ctx SpecContext) {
			d := createCamera(ctx, func(s *camera.Camera) { s.Name = "Boiler Room" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{SearchTerm: "boiler room"},
			))
			Expect(lo.Map(res.Cameras, func(s camera.Camera, _ int) camera.Key {
				return s.Key
			})).To(ContainElement(d.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			a := createCamera(ctx)
			b := createCamera(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					Where: &camera.Where{Key: &filter.Set[camera.Key]{
						In: []camera.Key{a.Key, b.Key},
					}},
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Cameras).To(HaveLen(1))
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createCamera(ctx)
			b := createCamera(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apicamera.RetrieveRequest{
				Where: &camera.Where{Key: &filter.Set[camera.Key]{
					In: []camera.Key{a.Key, b.Key},
				}},
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Cameras).To(HaveLen(1))
			req.After = &apicamera.Cursor{Key: first.Cameras[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Cameras).To(HaveLen(1))
			Expect(second.Cameras[0].Key).
				ToNot(Equal(first.Cameras[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			d := createCamera(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					SearchTerm: d.Name,
					After:      &apicamera.Cursor{Key: d.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apicamera.RetrieveRequest{
				Where: &camera.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no cameras for a zero limit", func(ctx SpecContext) {
			createCamera(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Cameras).To(BeEmpty())
		})

		It("Should return no cameras for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicamera.RetrieveRequest{
					Where: &camera.Where{Key: &filter.Set[camera.Key]{Eq: &missing}},
				},
			))
			Expect(res.Cameras).To(BeEmpty())
		})

		testutil.DescribeNameOrder(func() testutil.NameOrder[camera.Key] {
			return testutil.NameOrder[camera.Key]{
				Create: func(ctx SpecContext, name string) camera.Key {
					return createCamera(
						ctx,
						func(b *camera.Camera) { b.Name = name },
					).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[camera.Key],
				) ([]testutil.Named[camera.Key], error) {
					req := apicamera.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &camera.Where{Name: &filter.String{In: q.Names}}
					}
					if q.Field != "" {
						req.Order = &apicamera.Order{
							Field:      apicamera.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apicamera.Cursor{Key: *q.After, Name: q.AfterName}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make([]testutil.Named[camera.Key], len(res.Cameras))
					for i, e := range res.Cameras {
						named[i] = testutil.Named[camera.Key]{Key: e.Key, Name: e.Name}
					}
					return named, nil
				},
			}
		})
	})

	Describe("Create", func() {
		testutil.ItRenamesIfTaken(func(
			ctx context.Context, name string, renameIfTaken bool,
		) (string, error) {
			testutil.GrantWrites(
				ctx, db, svc, u, cameraType, svc.Rack.EmbeddedKey.ResourceID(),
			)
			record := newCamera()
			record.Key, record.Name = uuid.Nil(), name
			res, err := create(testutil.AuthedCtx(ctx, u), apicamera.CreateRequest{
				Cameras:       []camera.Camera{record},
				RenameIfTaken: renameIfTaken,
			})
			if err != nil {
				return "", err
			}
			return res.Cameras[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				s := newCamera()
				s.Key = uuid.Nil()
				req := func() apicamera.CreateRequest {
					return apicamera.CreateRequest{Cameras: []camera.Camera{s}}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Cameras[0].Key).To(Equal(res.Cameras[0].Key))
				key := res.Cameras[0].Key
				Expect(key).ToNot(Equal(uuid.Nil()))
				Expect(retrieveCamera(ctx, key).Name).To(Equal(s.Name))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.RTSP.Cameras.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newCamera()
			s.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{Cameras: []camera.Camera{s}},
			))
			key := res.Cameras[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveCamera(ctx, key).Name).To(Equal(s.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_rtsp_camera_action_set",
			)
			s := newCamera()
			MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{
					Cameras:     []camera.Camera{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
			Expect(next(s.Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newCamera()
			s.Status = &camera.Status{Message: "Camera connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{Cameras: []camera.Camera{s}},
			))
			Expect(res.Cameras[0].Status).To(BeNil())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})

		It("Should reject the request without update access on the rack", func(
			ctx SpecContext,
		) {
			testutil.Grant(ctx, db, svc, u, testutil.Writes(), cameraType, statusType)
			s := newCamera()
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{Cameras: []camera.Camera{s}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{Cameras: []camera.Camera{newCamera()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid camera", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicamera.CreateRequest{Cameras: []camera.Camera{
					newCamera(
						func(s *camera.Camera) { s.Address.Host = "" },
					),
				}},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Dispatch", func() {
		set := func(
			s camera.Camera,
			path string,
			value any,
		) apicamera.DispatchRequest {
			return apicamera.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions: []camera.Action{camera.NewSetAction(camera.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should rename the camera and keep its bindings", func(ctx SpecContext) {
			ch := createChannels(ctx, 2)
			s := createCamera(ctx, func(s *camera.Camera) {
				s.Reads = []camera.Read{{Key: "live", Path: "/live", Channel: ch[1]}}
			})
			grantWrites(ctx, s.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed")))
			got := retrieveCamera(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Reads).To(Equal(s.Reads))
		})

		It("Should move a camera only with update access on the new rack", func(
			ctx SpecContext,
		) {
			other := rack.Rack{
				Name:         "Other",
				Integrations: []rack.Integration{"rtsp"},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			s := createCamera(ctx)
			move := set(s, "rack", other.Key)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), move)).
				Error().To(MatchError(access.ErrDenied))
			testutil.Grant(
				ctx,
				db,
				svc,
				u,
				[]access.Action{access.ActionUpdate},
				other.ResourceID(),
			)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), move))
			Expect(retrieveCamera(ctx, s.Key).Rack).To(Equal(other.Key))
		})

		It("Should reject an invalid write", func(ctx SpecContext) {
			s := createCamera(ctx)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", ""))).
				Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createCamera(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveCamera(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the camera when delete is granted", func(ctx SpecContext) {
			s := createCamera(ctx)
			grantWrites(ctx, s.Rack)
			MustSucceed(del(
				testutil.AuthedCtx(ctx, u),
				apicamera.DeleteRequest{Keys: []camera.Key{s.Key}},
			))
			Expect(svc.RTSP.Cameras.NewRetrieve().
				Where(camera.MatchKeys(s.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			s := createCamera(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apicamera.DeleteRequest{Keys: []camera.Key{s.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveCamera(ctx, s.Key).Key).To(Equal(s.Key))
		})
	})
})
