// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apirole "github.com/synnaxlabs/synnax/pkg/api/access/role"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apienumeration "github.com/synnaxlabs/synnax/pkg/api/enumeration"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Restrict", func() {
	createRole := func(ctx SpecContext, name string) role.Role {
		GinkgoHelper()
		r := role.Role{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RBAC.Role.NewWriter(tx, false).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	roleExists := func(ctx SpecContext, key role.Key) bool {
		GinkgoHelper()
		return MustSucceed(svc.RBAC.Role.NewRetrieve().
			Where(role.MatchKeys(key)).
			Exists(ctx, db))
	}

	It("Should name the records of a delete that a reference refuses", func(
		ctx SpecContext,
	) {
		r := createRole(ctx, "Operator")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.User.NewWriter(tx).Create(ctx, user.User{
				Name: "Holder",
				Role: r.Key,
			})
			return err
		})).To(Succeed())
		Expect(post(
			rootToken,
			"/api/v1/access/role/delete",
			apirole.DeleteRequest{Keys: []role.Key{r.Key}},
			nil,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot delete role Operator because user Holder uses it as its role",
			)),
		))
		Expect(roleExists(ctx, r.Key)).To(BeTrue())
	})

	It("Should not name a holder that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		r := createRole(ctx, "Supervisor")
		var holder user.User
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			holder, err = svc.User.NewWriter(tx).Create(ctx, user.User{
				Name: "Hidden",
				Role: r.Key,
			})
			return err
		})).To(Succeed())
		creds := auth.Credentials{
			Username: "caller-" + uuid.New().String(),
			Password: "synnax-password",
		}
		caller := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			svc.RBAC,
			svc.User,
			user.User{Name: creds.Username},
		))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Password.NewWriter(tx).Set(
				ctx,
				caller.ResourceID(),
				creds.Username,
				MustSucceed(svc.Password.Hash(creds.Password)),
			)
		})).To(Succeed())
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			svc.RBAC,
			svc.User,
			caller.Key,
			[]access.Action{access.ActionRetrieve, access.ActionDelete},
			r.ResourceID(),
		))
		var login session.CreateResponse
		Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
			Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
		}, &login)).To(Succeed())
		Expect(post(
			login.Token,
			"/api/v1/access/role/delete",
			apirole.DeleteRequest{Keys: []role.Key{r.Key}},
			nil,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot delete role Supervisor because the user that uses it as its "+
					"role is not visible to you; ask someone who can see it to remove "+
					"the use",
			)),
			Not(MatchError(ContainSubstring(holder.Key.String()))),
		))
		Expect(roleExists(ctx, r.Key)).To(BeTrue())
	})

	It("Should delete a record that no reference holds", func(ctx SpecContext) {
		r := createRole(ctx, "Unused")
		Expect(post(
			rootToken,
			"/api/v1/access/role/delete",
			apirole.DeleteRequest{Keys: []role.Key{r.Key}},
			nil,
		)).To(Succeed())
		Expect(roleExists(ctx, r.Key)).To(BeFalse())
	})

	It("Should keep an error that holds no refused delete", func() {
		// A batch.Payload does not encode, so the body is a map.
		Expect(post(rootToken, "/api/v1/batch", map[string]any{
			"requests": []map[string]any{
				{"endpoint": "/does-not-exist", "payload": nil},
			},
		}, nil)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"/does-not-exist" cannot run in a batch`)),
		))
	})

	Describe("A link between two projects", func() {
		var (
			stand3, stand4 project.Project
			helium         color.Named
		)
		BeforeEach(func(ctx SpecContext) {
			stand3 = project.Project{Name: "stand_3 " + uuid.New().String()}
			stand4 = project.Project{Name: "stand_4 " + uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.Project.NewWriter(tx)
				if err := w.Create(ctx, &stand3); err != nil {
					return err
				}
				if err := w.Create(ctx, &stand4); err != nil {
					return err
				}
				helium = color.Named{Name: "Helium", Project: &stand4.Key}
				return svc.Color.NewWriter(tx).Create(ctx, &helium)
			})).To(Succeed())
		})
		inStand3 := func(entries ...enumeration.Entry) enumeration.Enumeration {
			return enumeration.Enumeration{
				Name:    "Purge Valve",
				Project: &stand3.Key,
				Entries: entries,
			}
		}
		open := func(ref color.RefVariant) enumeration.Entry {
			return enumeration.Entry{
				Key:   "open",
				Name:  "Open",
				Value: 1,
				Color: &color.Ref{Variant: ref},
			}
		}

		It("Should name the target and both projects of a refused create", func() {
			Expect(post(
				rootToken,
				"/api/v1/enumeration/create",
				apienumeration.CreateRequest{
					Enumerations: []enumeration.Enumeration{
						inStand3(open(color.NamedRef{Key: helium.Key})),
					},
				},
				nil,
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"the enumeration is in project "+stand3.Name+", so it cannot use "+
						"color Helium of project "+stand4.Name,
				)),
			))
		})

		It("Should say that a refused holder is in Global", func() {
			global := inStand3(open(color.NamedRef{Key: helium.Key}))
			global.Project = nil
			Expect(post(
				rootToken,
				"/api/v1/enumeration/create",
				apienumeration.CreateRequest{
					Enumerations: []enumeration.Enumeration{global},
				},
				nil,
			)).To(MatchError(ContainSubstring(
				"the enumeration is in Global, so it cannot use color Helium of project " +
					stand4.Name,
			)))
		})

		It("Should name both records of a refused move to another tier", func(
			ctx SpecContext,
		) {
			g := group.Group{
				Name:  channeltestutil.UniqueChannelName(),
				Scope: resource.TypeChannel,
			}
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Group.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				_, err := svc.Calculation.NewWriter(tx).CreateOutput(
					ctx,
					&calculation.Calculation{
						Expression: "return " + g.Name + "." + ch.Name + " * 2",
					},
					channel.Channel{Name: channeltestutil.UniqueChannelName()},
				)
				return err
			})).To(Succeed())
			Expect(post(rootToken, "/api/v1/impact/apply", apiimpact.ApplyRequest{
				Change: apiimpact.Change{Variant: apiimpact.MoveToTierChange{
					Groups:  []group.Key{g.Key},
					Project: &stand3.Key,
				}},
			}, nil)).To(MatchError(MatchRegexp(
				"calculation .* is in Global, so it cannot use channel .*" + ch.Name +
					" of project " + stand3.Name,
			)))
		})

		It("Should name the holder of a refused edit", func(ctx SpecContext) {
			stored := []enumeration.Enumeration{inStand3(open(color.FixedRef{}))}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Enumeration.NewWriter(tx).CreateMany(ctx, stored)
			})).To(Succeed())
			Expect(post(
				rootToken,
				"/api/v1/enumeration/dispatch",
				apienumeration.DispatchRequest{
					Key: stored[0].Key,
					Actions: []enumeration.Action{
						enumeration.NewSetAction(enumeration.SetPayload{
							Path:  []string{"entries", "open", "color"},
							Value: color.Ref{Variant: color.NamedRef{Key: helium.Key}},
						}),
					},
				},
				nil,
			)).To(MatchError(ContainSubstring(
				"enumeration Purge Valve is in project " + stand3.Name + ", so it cannot use " +
					"color Helium of project " + stand4.Name,
			)))
		})
	})

	Describe("A delete that a holder the user cannot see refuses", func() {
		var (
			token string
			ch    channel.Channel
			tsk   task.Task
		)
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			dev := modbustestutil.NewServer(svc.Rack.EmbeddedKey)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				if err := svc.Modbus.Servers.NewWriter(tx).
					Create(ctx, &dev); err != nil {
					return err
				}
				tsk = modbustestutil.NewReadTask(dev.Key, ch.Key())
				return svc.Task.NewWriter(tx).Create(ctx, &tsk)
			})).To(Succeed())
			u := MustSucceed(
				rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
					Name: "user-" + uuid.New().String(),
				}),
			)
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				u.Key,
				[]access.Action{access.ActionRetrieve, access.ActionDelete},
				channel.ResourceID(ch.Key()),
			))
			creds := auth.Credentials{Username: u.Name, Password: "synnax-password"}
			hash := MustSucceed(svc.Password.Hash(creds.Password))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Password.NewWriter(tx).
					Set(ctx, user.ResourceID(u.Key), creds.Username, hash)
			})).To(Succeed())
			var login session.CreateResponse
			Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
				Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
			}, &login)).To(Succeed())
			token = login.Token
		})
		deleteOf := func() apiimpact.Change {
			return apiimpact.Change{
				Variant: apiimpact.DeleteChange{
					Records: []resource.ID{channel.ResourceID(ch.Key())},
				},
			}
		}

		DescribeTable("Should not name the holder",
			func(send func() error) {
				Expect(send()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot delete channel "+ch.Name+" because the task that uses "+
							"it is not visible to you; ask someone who can see it to "+
							"remove the use",
					)),
					Not(MatchError(ContainSubstring(tsk.Key.String()))),
				))
			},
			Entry("on the channel delete route", func() error {
				return post(token, "/api/v1/channel/delete", apichannel.DeleteRequest{
					Keys: channel.Keys{ch.Key()},
				}, nil)
			}),
			Entry("on an apply with no plan", func() error {
				return post(token, "/api/v1/impact/apply", apiimpact.ApplyRequest{
					Change: deleteOf(),
				}, nil)
			}),
		)
	})

	Describe("A delete that an RTSP camera the user cannot see refuses", func() {
		var (
			token string
			live  channel.Channel
			cam   camera.Camera
		)
		BeforeEach(func(ctx SpecContext) {
			live = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &live)
			})).To(Succeed())
			host := rack.Rack{Name: "Cameras", Integrations: []rack.Integration{"rtsp"}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &host)
			})).To(Succeed())
			cam = camera.Camera{}
			cam.SetDefaults()
			cam.Rack = host.Key
			cam.Name = "Test Stand Camera " + uuid.New().String()
			cam.Address = net.Address{Host: "camera.example.com"}
			cam.Reads = []camera.Read{{Key: "live", Path: "/live", Channel: live.Key()}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RTSP.Cameras.NewWriter(tx).Create(ctx, &cam)
			})).To(Succeed())
			u := MustSucceed(
				rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
					Name: "user-" + uuid.New().String(),
				}),
			)
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				u.Key,
				[]access.Action{access.ActionRetrieve, access.ActionDelete},
				channel.ResourceID(live.Key()),
			))
			creds := auth.Credentials{Username: u.Name, Password: "synnax-password"}
			hash := MustSucceed(svc.Password.Hash(creds.Password))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Password.NewWriter(tx).
					Set(ctx, user.ResourceID(u.Key), creds.Username, hash)
			})).To(Succeed())
			var login session.CreateResponse
			Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
				Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
			}, &login)).To(Succeed())
			token = login.Token
		})
		deleteOf := func() apiimpact.Change {
			return apiimpact.Change{
				Variant: apiimpact.DeleteChange{
					Records: []resource.ID{channel.ResourceID(live.Key())},
				},
			}
		}

		DescribeTable("Should not name the camera",
			func(send func() error) {
				Expect(send()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot delete channel "+live.Name+" because the rtsp_camera "+
							"that uses it as its reads.channel is not visible to you; ask "+
							"someone who can see it to remove the use",
					)),
					Not(MatchError(ContainSubstring(cam.Key.String()))),
				))
			},
			Entry("on the channel delete route", func() error {
				return post(token, "/api/v1/channel/delete", apichannel.DeleteRequest{
					Keys: channel.Keys{live.Key()},
				}, nil)
			}),
			Entry("on an apply with no plan", func() error {
				return post(token, "/api/v1/impact/apply", apiimpact.ApplyRequest{
					Change: deleteOf(),
				}, nil)
			}),
		)
	})
})
